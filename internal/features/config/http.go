package config

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

const bodyMax = 256 << 10

func Mount(mux *http.ServeMux, hub *stream.Hub, deps Deps) {
	mux.HandleFunc("GET /api/config/builtins", handleBuiltins)
	mux.HandleFunc("GET /api/config/schema", handleSchema)
	mux.HandleFunc("POST /api/config/validate", handleValidate)
	mux.HandleFunc("POST /api/config/plan", handlePlan)
	mux.HandleFunc("GET /api/instances/{name}/config", handleStatus)
	mux.HandleFunc("GET /api/instances/{name}/config/export", handleExport)
	mux.HandleFunc("POST /api/instances/{name}/config/verify", handleVerify(deps))
	mux.HandleFunc("POST /api/instances/{name}/config/apply", handleApply(hub, deps))
}

func handleBuiltins(w http.ResponseWriter, _ *http.Request) {
	httpjson.WriteJSON(w, http.StatusOK, localnetconfig.BuiltinsReport())
}

func handleSchema(w http.ResponseWriter, _ *http.Request) {
	httpjson.WriteJSON(w, http.StatusOK, json.RawMessage(localnetconfig.JSONSchema()))
}

func decodeRequest(w http.ResponseWriter, r *http.Request, req any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpjson.WriteError(w, http.StatusRequestEntityTooLarge, "LocalNet config files are limited to 256 KiB", nil)
			return false
		}
		httpjson.WriteError(w, http.StatusBadRequest, "invalid request body: "+err.Error(), nil)
		return false
	}
	return true
}

func baseDirs(w http.ResponseWriter, baseDir string) ([]string, bool) {
	if baseDir == "" {
		return nil, true
	}
	if !filepath.IsAbs(baseDir) {
		httpjson.WriteError(w, http.StatusBadRequest, "base_dir must be an absolute path", nil)
		return nil, false
	}
	return []string{filepath.Clean(baseDir)}, true
}

func handleValidate(w http.ResponseWriter, r *http.Request) {
	var req types.LocalNetConfigValidateRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	dirs, ok := baseDirs(w, req.BaseDir)
	if !ok {
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, localnetconfig.Check([]byte(req.YAML), localnetconfig.CheckOptions{SpliceVersion: req.SpliceVersion, Strict: req.Strict, Dirs: dirs, Project: localnetconfig.CurrentProject()}))
}

func handlePlan(w http.ResponseWriter, r *http.Request) {
	var req types.LocalNetConfigPlanRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	if req.Instance != "" {
		if err := registry.ValidateName(req.Instance); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "instance: "+err.Error(), nil)
			return
		}
	}
	dirs, ok := baseDirs(w, req.BaseDir)
	if !ok {
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, planReport([]byte(req.YAML), req.Instance, dirs))
}
