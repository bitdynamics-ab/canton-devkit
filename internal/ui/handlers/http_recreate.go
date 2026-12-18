package handlers

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/progress"
)

func profilesFromComposeFiles(files []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range files {
		base := f
		if i := strings.LastIndexByte(f, '/'); i >= 0 {
			base = f[i+1:]
		}
		switch base {
		case "observability.yaml":
			if !seen[localnet.ObservabilityProfileName] {
				out = append(out, localnet.ObservabilityProfileName)
				seen[localnet.ObservabilityProfileName] = true
			}
		case "tokens-v2.yaml":
			if !seen[localnet.TokensV2ProfileName] {
				out = append(out, localnet.TokensV2ProfileName)
				seen[localnet.TokensV2ProfileName] = true
			}
		}
	}
	return out
}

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
		hub.EnableBuffering(topic, progressBufferCap)

		recordedVersion := prior.SpliceVersion
		recordedProfiles := prior.Profiles
		if len(recordedProfiles) == 0 {
			recordedProfiles = profilesFromComposeFiles(prior.ComposeFiles)
		}

		go func() {
			defer cancelJob()
			defer hub.ClearBuffer(topic)
			defer jobs.Unregister(name)
			recreateWork(jobCtx, hub, name, recordedVersion, recordedProfiles)
		}()

		httpjson.WriteJSON(w, http.StatusAccepted, upAcceptedResponse{
			SchemaVersion: types.SchemaVersion,
			Instance:      name,
			EventsURL:     "/api/instances/" + name + "/events",
		})
	}
}

var recreateWork = realRecreateWork

func realRecreateWork(ctx context.Context, hub *stream.Hub, name, version string, profiles []string) {
	prog := progress.NewSSEProgress(hub, name)

	var downOut, downErr bytes.Buffer
	downExit := localnet.RunDown(ctx, &downOut, &downErr,
		&localnet.DownOptions{Name: name})
	if downExit != exitcode.ExitSuccess {
		log.Printf("restart instance %q: down phase failed exit=%d err=%s",
			name, downExit, downErr.String())
		prog.Warn("down phase failed during restart: " +
			firstNonWarningLine(downErr.String()))
	}

	upOpts := &localnet.UpOptions{
		Name:     name,
		Version:  version,
		Profiles: profiles,
	}
	exitCode := runUp(ctx, prog, upOpts)
	log.Printf("restart instance %q: down_exit=%d up_exit=%d",
		name, downExit, exitCode)
}
