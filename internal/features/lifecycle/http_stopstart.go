package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func handleStopInstance() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), downTimeout)
		defer cancel()

		var outBuf, errBuf bytes.Buffer
		exit := RunStop(ctx, &outBuf, &errBuf, &StopOptions{Name: name})
		if exit == exitcode.ExitSuccess {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		status := http.StatusInternalServerError
		switch exit {
		case exitcode.ExitUserError:
			status = http.StatusBadRequest
		case exitcode.ExitTimeout:
			status = http.StatusRequestTimeout
		}
		cause := firstNonWarningLine(errBuf.String())
		if cause == "" {
			cause = "operation failed with exit code " + strconv.FormatUint(uint64(exit), 10)
		}
		httpjson.WriteErrorWithCode(w, status, "STOP_FAILED", cause)
	}
}

func handleStartInstance(hub *stream.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := instancename.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}

		state, err := registry.Read(name)
		if err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound, httpjson.ErrCodeNotFound,
					"instance "+name+" not registered",
					"create it first via POST /api/instances")
				return
			}
			httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
			return
		}
		switch state.Status {
		case registry.StatusRunning:
			w.WriteHeader(http.StatusNoContent)
			return
		case registry.StatusPaused:
			httpjson.WriteErrorWithCode(w, http.StatusConflict, "INSTANCE_PAUSED",
				"instance "+name+" is paused",
				"resume it via POST /api/instances/"+name+"/resume")
			return
		}

		existing, listErr := listContainers(r.Context(), state.ComposeProject)
		if listErr == nil && len(existing) > 0 && !localnetconfig.Unapplied(state) {
			ctx, cancel := context.WithTimeout(r.Context(), downTimeout)
			defer cancel()
			var outBuf, errBuf bytes.Buffer
			exit := runStart(ctx,
				progress.NewTextProgress(io.Discard, io.Discard),
				&outBuf, &errBuf,
				&StartOptions{Name: name, SkipWait: true})
			if exit == exitcode.ExitSuccess {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			status := http.StatusInternalServerError
			switch exit {
			case exitcode.ExitUserError:
				status = http.StatusBadRequest
			case exitcode.ExitTimeout:
				status = http.StatusRequestTimeout
			}
			cause := firstNonWarningLine(errBuf.String())
			if cause == "" {
				cause = "operation failed with exit code " + strconv.FormatUint(uint64(exit), 10)
			}
			httpjson.WriteErrorWithCode(w, status, "START_FAILED", cause)
			return
		}

		startBringUp(w, name, state.SpliceVersion, hub)
	}
}

func startBringUp(w http.ResponseWriter, name, version string, hub *stream.Hub) {
	jobCtx, cancelJob := context.WithTimeout(context.Background(), upJobTimeout)
	if !jobs.Register(name, cancelJob) {
		cancelJob()
		httpjson.WriteErrorWithCode(w, http.StatusConflict,
			"INSTANCE_CREATING",
			"instance "+name+" is already being brought up",
			"open /api/instances/"+name+"/events to watch the existing run")
		return
	}

	topic := progress.TopicFor(name)
	hub.EnableBuffering(topic, progress.BufferCap)

	opts := &UpOptions{Name: name, Version: version, SkipVerify: true}
	go func() {
		defer cancelJob()
		defer jobs.Unregister(name)
		defer hub.EndBuffer(topic, progress.EndedBufferTTL)
		prog := progress.NewSSEProgress(hub, name, types.OperationUp)
		exitCode := runUp(jobCtx, prog, opts)
		log.Printf("start (bring-up) instance %q: exit_code=%d", name, exitCode)
	}()

	httpjson.WriteJSON(w, http.StatusAccepted, types.CreateInstanceAccepted{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		EventsURL:     "/api/instances/" + name + "/events",
	})
}
