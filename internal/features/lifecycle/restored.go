package lifecycle

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

var errRestorePending = snapshotfile.RestorePending

func (o *UpOptions) refuseOnRecord() error {
	existing, err := registry.Read(o.Name)
	switch {
	case errors.Is(err, registry.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("%s: %w", unreadableStateRefusal(o.Name), err)
	case existing.RestorePending:
		return errRestorePending(o.Name)
	}
	return nil
}

func needsUp(state *registry.State) string {
	switch {
	case state.RecreateContainers:
		return notUpSinceRestore(state.Name)
	case localnetconfig.Unapplied(state):
		return notUpWithConfig(state.Name)
	}
	return ""
}

func notUpSinceRestore(name string) string {
	return fmt.Sprintf("%q has not been up since a snapshot was loaded into it", name)
}

func refuseRestart(state *registry.State) error {
	switch {
	case state.RestorePending:
		return progress.WithCode(errRestorePending(state.Name), ErrCodeRestorePending)
	case state.RecreateContainers:
		return progress.WithCode(fmt.Errorf(
			"%s, so its containers may be missing or out of date. Run `localnet up %s` to create or replace them",
			notUpSinceRestore(state.Name), state.Name), ErrCodeRecreateRequired)
	}
	return nil
}

func refuseContainerRestart(state *registry.State) error {
	if refuseRestart(state) == nil {
		return nil
	}
	state, err := readUnlessBusy(state)
	if err != nil {
		return err
	}
	return refuseRestart(state)
}

func readUnlessBusy(state *registry.State) (*registry.State, error) {
	release, err := registry.Lock(state.Name)
	if err != nil {
		return nil, progress.WithCode(err, ErrCodeInstanceBusy)
	}
	defer release()
	if fresh, err := registry.Read(state.Name); err == nil {
		return fresh, nil
	}
	return state, nil
}

func refuseRestorePending(w http.ResponseWriter, state *registry.State) bool {
	if !state.RestorePending {
		return false
	}
	fresh, err := readUnlessBusy(state)
	switch {
	case err != nil:
		writeInstanceBusy(w, state.Name)
	case fresh.RestorePending:
		httpjson.WriteErrorWithCode(w, http.StatusConflict,
			ErrCodeRestorePending, errRestorePending(state.Name).Error())
	default:
		return false
	}
	return true
}

func writeRefusal(w http.ResponseWriter, name string, err error) {
	code := progress.CodeOf(err)
	if code == ErrCodeInstanceBusy {
		writeInstanceBusy(w, name)
		return
	}
	httpjson.WriteErrorWithCode(w, http.StatusConflict, code, err.Error())
}
