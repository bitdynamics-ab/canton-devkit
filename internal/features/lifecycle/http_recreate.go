package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func handleRecreateInstance(hub *stream.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := instancename.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}

		jobCtx, cancelJob := context.WithTimeout(context.Background(),
			upJobTimeout+downTimeout)
		if !jobs.Register(name, cancelJob) {
			cancelJob()
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_CREATING",
				"instance "+name+" is already being created or restarted",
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

		topic := progress.TopicFor(name)
		hub.EnableBuffering(topic, progress.BufferCap)

		recordedVersion := prior.SpliceVersion

		go func() {
			defer cancelJob()
			defer jobs.Unregister(name)
			defer hub.EndBuffer(topic, progress.EndedBufferTTL)
			recreateWork(jobCtx, hub, name, recordedVersion)
		}()

		httpjson.WriteJSON(w, http.StatusAccepted, types.CreateInstanceAccepted{
			SchemaVersion: types.SchemaVersion,
			Instance:      name,
			EventsURL:     "/api/instances/" + name + "/events",
		})
	}
}

var recreateWork = realRecreateWork

func realRecreateWork(ctx context.Context, hub *stream.Hub, name, version string) {
	prog := progress.NewSSEProgress(hub, name, types.OperationUp)

	var downOut, downErr bytes.Buffer
	downExit := RunDown(ctx, &downOut, &downErr,
		&DownOptions{Name: name})
	if downExit != exitcode.ExitSuccess {
		log.Printf("restart instance %q: down phase failed exit=%d err=%s",
			name, downExit, downErr.String())
		prog.Warn("down phase failed during restart: " +
			firstNonWarningLine(downErr.String()))
	}

	exitCode := runUp(ctx, prog, &UpOptions{Name: name, Version: version})
	log.Printf("restart instance %q: down_exit=%d up_exit=%d",
		name, downExit, exitCode)
}
