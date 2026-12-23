package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func handleResumeInstance(hub *stream.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := instancename.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, upBodyMax)
		var req types.ResumeInstanceRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && err != io.EOF {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid request body",
				"the body should be empty or {\"skip_provision\":true}")
			return
		}

		jobCtx, cancelJob := context.WithTimeout(context.Background(), upJobTimeout)
		if !jobs.Register(name, cancelJob) {
			cancelJob()
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_CREATING",
				"instance "+name+" is already being brought up",
				"open /api/instances/"+name+"/events to watch the existing run")
			return
		}

		prior, err := registry.Read(name)
		if err != nil {
			jobs.Unregister(name)
			cancelJob()
			if errors.Is(err, registry.ErrNotFound) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					httpjson.ErrCodeNotFound,
					"instance "+name+" not registered",
					"create it first via POST /api/instances")
				return
			}
			httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
			return
		}
		if prior.Status == registry.StatusRunning && runningEntryIsLive(r.Context(), prior) {
			jobs.Unregister(name)
			cancelJob()
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_RUNNING",
				"instance "+name+" is already running",
				"to restart, stop it first via POST /api/instances/"+name+"/down")
			return
		}

		topic := progress.TopicFor(name)
		hub.EnableBuffering(topic, progress.BufferCap)

		opts := &UpOptions{
			Name:          name,
			Version:       prior.SpliceVersion,
			SkipProvision: req.SkipProvision,
		}

		go func() {
			defer cancelJob()
			defer jobs.Unregister(name)
			defer hub.EndBuffer(topic, progress.EndedBufferTTL)
			prog := progress.NewSSEProgress(hub, name, types.OperationUp)
			exitCode := runUp(jobCtx, prog, opts)
			log.Printf("resume instance %q: exit_code=%d", name, exitCode)
		}()

		httpjson.WriteJSON(w, http.StatusAccepted, types.CreateInstanceAccepted{
			SchemaVersion: types.SchemaVersion,
			Instance:      name,
			EventsURL:     "/api/instances/" + name + "/events",
		})
	}
}

func runningEntryIsLive(ctx context.Context, s *registry.State) bool {
	live, err := liveContainersExist(ctx, s.ComposeProject, listContainers)
	return err != nil || live
}
