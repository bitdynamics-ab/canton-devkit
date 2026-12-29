package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

func handleCreate(hub *stream.Hub, knownProfiles []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, createBodyMax)

		var req types.CreateInstanceRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				httpjson.WriteErrorWithCode(w, http.StatusRequestEntityTooLarge,
					httpjson.ErrCodeRequestTooLarge,
					"request body too large",
					"the request, with its LocalNet config, is limited to 256 KiB")
				return
			}
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid request body",
				"the body must be JSON: {\"name\":\"<dns-label>\", \"version\":\"<tag>\"?, \"config_yaml\":\"<LocalNet config>\"?}")
			return
		}

		if req.Name == "" && req.ConfigYAML != "" {
			req.Name = localnetconfig.InstanceName([]byte(req.ConfigYAML))
		}
		if req.ConfigBaseDir != "" && !filepath.IsAbs(req.ConfigBaseDir) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"config_base_dir must be an absolute path")
			return
		}

		if err := instancename.ValidateName(req.Name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error(),
				"names must be lowercase DNS labels (a-z, 0-9, hyphen); 1–63 chars; can't start or end with hyphen")
			return
		}

		if err := ValidateObservabilityMode(ObservabilityMode(req.ObservabilityMode)); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				err.Error(),
				"observability_mode must be one of: auto, shared, per-instance")
			return
		}

		if _, err := registry.Read(req.Name); err == nil {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_EXISTS",
				"instance "+req.Name+" already exists",
				"pick a different name, or stop the existing one first via `"+invocation.Name()+" localnet down "+req.Name+"`")
			return
		}
		if jobs.Active(req.Name) {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_CREATING",
				"instance "+req.Name+" is already being created",
				"open the progress stream at /api/instances/"+req.Name+"/events to watch the existing run")
			return
		}

		opts := upOptionsFromRequest(req, knownProfiles)
		run, err := loadConfig(opts, nil)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"the LocalNet config cannot be used: "+err.Error())
			return
		}
		version := req.Version
		if run != nil {
			version = run.plan.SpliceVersion
		}

		if gateVersion, ok := resolveForGate(r.Context(), version, req.AllowUncurated); ok {
			report := runPreflightForVersion(r.Context(), gateVersion, run.memory())
			if !report.OK {
				w.Header().Set("X-Preflight-Failed", "1")
				httpjson.WriteJSON(w, http.StatusUnprocessableEntity, report)
				return
			}
		} else if !req.AllowUncurated {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"unknown splice version: "+version,
				"call GET /api/splice/versions for the curated list, or set allow_uncurated to bypass")
			return
		}

		topic := progress.TopicFor(req.Name)
		hub.EnableBuffering(topic, progress.BufferCap)

		jobCtx, cancelJob := context.WithTimeout(context.Background(), upJobTimeout)
		if !jobs.Register(req.Name, cancelJob) {
			cancelJob()
			hub.ClearBuffer(topic)
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_CREATING",
				"instance "+req.Name+" is already being created",
				"open /api/instances/"+req.Name+"/events to watch the existing run")
			return
		}

		if err := ValidateProfiles(req.Profiles, knownProfiles); err != nil {
			cancelJob()
			hub.ClearBuffer(topic)
			jobs.Unregister(req.Name)
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				err.Error(),
				"supported profiles: "+strings.Join(knownProfiles, ", "))
			return
		}

		if req.PortBase != 0 {
			nPorts := len(uiports.EnvVars())
			for _, p := range req.Profiles {
				if p == sidecars.ObservabilityProfile {
					nPorts += len(ObservabilityPortEnvVars())
				}
			}
			maxBase := 65535 - nPorts
			if req.PortBase < uiports.MinBase || req.PortBase > maxBase {
				cancelJob()
				hub.ClearBuffer(topic)
				jobs.Unregister(req.Name)
				httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
					httpjson.ErrCodeInvalidRequest,
					fmt.Sprintf("port_base %d is out of range", req.PortBase),
					fmt.Sprintf("use 0 (auto) or a base in %d..%d", uiports.MinBase, maxBase))
				return
			}
		}

		go func() {
			defer cancelJob()
			defer hub.ClearBuffer(topic)
			defer jobs.Unregister(req.Name)

			prog := progress.NewSSEProgress(hub, req.Name, upOperation.Name)
			exitCode := runUp(jobCtx, prog, opts)
			log.Printf("create instance %q: exit_code=%d", req.Name, exitCode)
		}()

		httpjson.WriteJSON(w, http.StatusAccepted, types.CreateInstanceAccepted{
			SchemaVersion: types.SchemaVersion,
			Instance:      req.Name,
			EventsURL:     "/api/instances/" + req.Name + "/events",
		})
	}
}

var resolveForGate = func(ctx context.Context, requested string, allowUncurated bool) (splice.Version, bool) {
	v, _, err := splice.ResolveOrUpstream(ctx, requested, allowUncurated)
	if err != nil {
		return splice.Version{}, false
	}
	return v, true
}

var runPreflightForVersion = preflight.Run
