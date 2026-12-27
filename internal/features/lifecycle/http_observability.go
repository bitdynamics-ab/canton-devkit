package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
)

const observabilityToggleTimeout = 90 * time.Second

var errInstanceNotRunning = errors.New("instance not running")

type observabilityToggleRequest struct {
	Prometheus *bool `json:"prometheus,omitempty"`
	Grafana    *bool `json:"grafana,omitempty"`
	Enabled    *bool `json:"enabled,omitempty"`
}

func (r observabilityToggleRequest) resolveTargets() (prom, graf bool, ok bool) {
	if r.Enabled != nil {
		prom = *r.Enabled
		graf = *r.Enabled
		ok = true
	}
	if r.Prometheus != nil {
		prom = *r.Prometheus
		ok = true
	}
	if r.Grafana != nil {
		graf = *r.Grafana
		ok = true
	}
	return
}

func handleObservabilityToggle() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := instancename.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		var req observabilityToggleRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid request body",
				`expected {"prometheus": true|false, "grafana": true|false} `+
					`(legacy {"enabled": true|false} also accepted)`)
			return
		}
		wantProm, wantGraf, ok := req.resolveTargets()
		if !ok {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"request body must set at least one of "+
					`"prometheus", "grafana", or "enabled"`)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), observabilityToggleTimeout)
		defer cancel()

		var state *registry.State
		var observed registry.Status
		var logBuf bytes.Buffer
		res, err := SetObservability(ctx, name, wantProm, wantGraf, &logBuf, func(locked *registry.State) error {
			state = locked
			view, err := probeRuntime(ctx, locked)
			if err != nil {
				return err
			}
			if observed = view.status; observed != registry.StatusRunning {
				return errInstanceNotRunning
			}
			return nil
		})
		if logBuf.Len() > 0 {
			log.Printf("observability toggle %q: %s", name, strings.TrimSpace(logBuf.String()))
		}
		switch {
		case errors.Is(err, sidecars.ErrInstanceBusy):
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_BUSY",
				"instance "+name+" is busy — another op holds the lock",
				"retry once the in-flight operation finishes")
			return
		case errors.Is(err, sidecars.ErrStateRead) && errors.Is(err, registry.ErrNotFound):
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		case errors.Is(err, sidecars.ErrStateRead):
			httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
			return
		case errors.Is(err, errInstanceNotRunning):
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_NOT_RUNNING",
				"instance "+name+" is not running (status="+string(observed)+")",
				"bring it up first via POST /api/instances/"+name+"/up")
			return
		case err != nil:
			log.Printf("observability toggle %q failed: %v", name, err)
			svc := failedObservabilityService(err)
			httpjson.WriteErrorWithCode(w, http.StatusBadGateway,
				"OBSERVABILITY_TOGGLE_FAIL",
				"failed to apply observability toggle: "+truncateForUser(err.Error()),
				"check `docker compose -p "+state.ComposeProject+" ps` and `docker logs "+state.ComposeProject+"-"+svc+"`")
			return
		}

		resp := map[string]any{
			"schema_version": types.SchemaVersion,
			"instance":       name,
			"prometheus":     res.Prometheus,
			"grafana":        res.Grafana,
			"enabled":        res.Prometheus && res.Grafana,
		}
		if res.PrometheusPort != 0 {
			resp["prometheus_ui"] = res.PrometheusPort
		}
		if res.GrafanaPort != 0 {
			resp["grafana_ui"] = res.GrafanaPort
		}
		if res.Warning != "" {
			resp["warning"] = res.Warning
		}
		httpjson.WriteJSON(w, http.StatusOK, resp)
	}
}

func failedObservabilityService(err error) string {
	if err != nil {
		msg := err.Error()
		if strings.HasPrefix(msg, "enable grafana") || strings.HasPrefix(msg, "disable grafana") {
			return "grafana"
		}
	}
	return "prometheus"
}

func truncateForUser(s string) string {
	const max = 400
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
