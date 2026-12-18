package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/progress"
)

type upRequest struct {
	Name              string   `json:"name"`
	Version           string   `json:"version,omitempty"`
	AllowUncurated    bool     `json:"allow_uncurated,omitempty"`
	Profiles          []string `json:"profiles,omitempty"`
	PortBase          int      `json:"port_base,omitempty"`
	ObservabilityMode string   `json:"observability_mode,omitempty"`
}

var allowedProfiles = func() map[string]bool {
	m := make(map[string]bool, len(localnet.KnownProfiles()))
	for _, p := range localnet.KnownProfiles() {
		m[p] = true
	}
	return m
}()

func handleCreate(hub *stream.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, upBodyMax)

		var req upRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				httpjson.WriteErrorWithCode(w, http.StatusRequestEntityTooLarge,
					httpjson.ErrCodeRequestTooLarge,
					"request body too large",
					"the create-instance body should be tiny — check you didn't paste binary data")
				return
			}
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid request body",
				"the body must be JSON: {\"name\":\"<dns-label>\", \"version\":\"<tag>\"?}")
			return
		}

		if err := instancename.ValidateName(req.Name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error(),
				"names must be lowercase DNS labels (a-z, 0-9, hyphen); 1–63 chars; can't start or end with hyphen")
			return
		}

		if err := localnet.ValidateObservabilityMode(localnet.ObservabilityMode(req.ObservabilityMode)); err != nil {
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
				"pick a different name, or stop the existing one first via `dpm localnet down "+req.Name+"`")
			return
		}
		if jobs.Active(req.Name) {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_CREATING",
				"instance "+req.Name+" is already being created",
				"open the progress stream at /api/instances/"+req.Name+"/events to watch the existing run")
			return
		}

		if gateVersion, ok := resolveForGate(r.Context(), req.Version, req.AllowUncurated); ok {
			report := runPreflightForVersion(r.Context(), gateVersion)
			if !report.OK {
				w.Header().Set("X-Preflight-Failed", "1")
				httpjson.WriteJSON(w, http.StatusUnprocessableEntity, report)
				return
			}
		} else if !req.AllowUncurated {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"unknown splice version: "+req.Version,
				"call GET /api/splice/versions for the curated list, or set allow_uncurated to bypass")
			return
		}

		topic := progress.TopicFor(req.Name)
		hub.EnableBuffering(topic, progressBufferCap)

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

		if err := localnet.ValidateProfiles(req.Profiles); err != nil {
			cancelJob()
			hub.ClearBuffer(topic)
			jobs.Unregister(req.Name)
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				err.Error(),
				"supported profiles: "+strings.Join(localnet.KnownProfiles(), ", "))
			return
		}

		if req.PortBase != 0 {
			nPorts := len(uiports.EnvVars())
			for _, p := range req.Profiles {
				if p == localnet.ObservabilityProfileName {
					nPorts += len(localnet.ObservabilityPortEnvVars())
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

		opts := &localnet.UpOptions{
			Name:              req.Name,
			Version:           req.Version,
			AllowUncurated:    req.AllowUncurated,
			Profiles:          req.Profiles,
			PortBase:          req.PortBase,
			ObservabilityMode: localnet.ObservabilityMode(req.ObservabilityMode),
		}

		go func() {
			defer cancelJob()
			defer hub.ClearBuffer(topic)
			defer jobs.Unregister(req.Name)

			prog := progress.NewSSEProgress(hub, req.Name)
			exitCode := runUp(jobCtx, prog, opts)
			log.Printf("create instance %q: exit_code=%d", req.Name, exitCode)
		}()

		httpjson.WriteJSON(w, http.StatusAccepted, upAcceptedResponse{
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
