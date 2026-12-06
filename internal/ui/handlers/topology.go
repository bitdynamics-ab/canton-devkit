package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

const topologyBodyMax = 256 << 10

func MountTopology(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/topology/builtins", handleTopologyBuiltins)
	mux.HandleFunc("GET /api/topology/schema", handleTopologySchema)
	mux.HandleFunc("POST /api/topology/validate", handleTopologyValidate)
	mux.HandleFunc("POST /api/topology/plan", handleTopologyPlan)
}

func handleTopologyBuiltins(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, topology.BuiltinsReport())
}

func handleTopologySchema(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, json.RawMessage(topology.JSONSchema()))
}

func decodeTopologyRequest(w http.ResponseWriter, r *http.Request, req any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, topologyBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "topology files are limited to 256 KiB", nil)
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error(), nil)
		return false
	}
	return true
}

func topologyBaseDirs(w http.ResponseWriter, baseDir string) ([]string, bool) {
	if baseDir == "" {
		return nil, true
	}
	if !filepath.IsAbs(baseDir) {
		writeError(w, http.StatusBadRequest, "base_dir must be an absolute path", nil)
		return nil, false
	}
	return []string{filepath.Clean(baseDir)}, true
}

func handleTopologyValidate(w http.ResponseWriter, r *http.Request) {
	var req types.TopologyValidateRequest
	if !decodeTopologyRequest(w, r, &req) {
		return
	}
	dirs, ok := topologyBaseDirs(w, req.BaseDir)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, topology.Check([]byte(req.YAML), topology.CheckOptions{SpliceVersion: req.SpliceVersion, Strict: req.Strict, Dirs: dirs, Project: topology.CurrentProject()}))
}

func handleTopologyPlan(w http.ResponseWriter, r *http.Request) {
	var req types.TopologyPlanRequest
	if !decodeTopologyRequest(w, r, &req) {
		return
	}
	if req.Instance != "" {
		if err := registry.ValidateName(req.Instance); err != nil {
			writeError(w, http.StatusBadRequest, "instance: "+err.Error(), nil)
			return
		}
	}
	dirs, ok := topologyBaseDirs(w, req.BaseDir)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, localnet.TopologyPlanReport([]byte(req.YAML), req.Instance, dirs, topology.CurrentProject()))
}
