package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const observabilityToggleTimeout = 90 * time.Second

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

		release, lerr := registry.Lock(name)
		if lerr != nil {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_BUSY",
				"instance "+name+" is busy — another op holds the lock",
				"retry once the in-flight operation finishes")
			return
		}
		defer release()

		state, err := registry.Read(name)
		if err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					httpjson.ErrCodeNotFound,
					"instance "+name+" not registered")
				return
			}
			httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
			return
		}
		if state.Status != registry.StatusRunning {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_NOT_RUNNING",
				"instance "+name+" is not running (status="+string(state.Status)+")",
				"bring it up first via POST /api/instances/"+name+"/up")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), observabilityToggleTimeout)
		defer cancel()

		var logBuf bytes.Buffer
		res, err := localnet.SetObservability(ctx, state, wantProm, wantGraf, &logBuf)
		if logBuf.Len() > 0 {
			log.Printf("observability toggle %q: %s", name, strings.TrimSpace(logBuf.String()))
		}
		if err != nil {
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
