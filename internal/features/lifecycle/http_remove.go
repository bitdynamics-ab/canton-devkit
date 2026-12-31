package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

type runRemoveFunc func(context.Context, io.Writer, io.Writer, *RemoveOptions) int

func handleRemoveInstance(hub *stream.Hub) http.HandlerFunc {
	return handleRemoveInstanceWithRunner(hub, RunRemove)
}

func handleRemoveInstanceWithRunner(hub *stream.Hub, runRemove runRemoveFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}

		if jobs.Active(name) {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_CREATING",
				"instance "+name+" is being created — cancel the bring-up first",
				"call DELETE /api/instances/"+name+"/up to cancel, then retry this DELETE")
			return
		}

		state, err := registry.Read(name)
		if err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				idx, ierr := registry.ReadIndex()
				if ierr != nil {
					httpjson.WriteError(w, http.StatusInternalServerError, "read registry index", ierr)
					return
				}
				indexed := false
				for _, e := range idx.Entries {
					if e.Name == name {
						indexed = true
						break
					}
				}
				if !indexed {
					httpjson.WriteErrorWithCode(w, http.StatusNotFound,
						httpjson.ErrCodeNotFound,
						"instance "+name+" not registered")
					return
				}
			} else {
				httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
				return
			}
		}

		force := r.URL.Query().Get("force") == "true"

		running := false
		if state != nil && !force {
			if running, err = hasLiveContainers(r.Context(), state); err != nil {
				log.Printf("remove instance %q: refused, cannot check containers: %v", name, err)
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"DOCKER_PROBE_FAILED",
					"cannot check whether "+name+" is running, so it was not removed",
					"retry once Docker answers, or retry with ?force=true to remove it anyway")
				return
			}
		}
		if running {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_RUNNING",
				"instance "+name+" is running — stop it first",
				"retry with ?force=true to stop and remove it, "+
					"or run `"+invocation.Name()+" localnet down "+name+"` from a terminal")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), downTimeout)
		defer cancel()

		var outBuf, errBuf bytes.Buffer
		exit := runRemove(ctx, &outBuf, &errBuf, &RemoveOptions{Name: name, Force: force})
		if exit == exitcode.ExitSuccess {
			hub.ClearBuffer(progress.TopicFor(name))
			log.Printf("remove instance %q via DELETE: ok", name)
			w.WriteHeader(http.StatusNoContent)
			return
		}

		status := http.StatusInternalServerError
		switch exit {
		case exitcode.ExitUserError:
			status = http.StatusConflict
		case exitcode.ExitTimeout:
			status = http.StatusRequestTimeout
		}
		cause := errBuf.String()
		if cause == "" {
			cause = "remove failed with exit code " + strconv.FormatUint(uint64(exit), 10)
		}
		log.Printf("remove instance %q: exit=%d out=%s err=%s", name, exit, outBuf.String(), cause)
		httpjson.WriteErrorWithCode(w, status,
			"REMOVE_FAILED",
			"failed to remove "+name+": "+firstNonWarningLine(cause),
			"retry with `"+invocation.Name()+" localnet remove "+name+"` from a terminal for full output")
	}
}
