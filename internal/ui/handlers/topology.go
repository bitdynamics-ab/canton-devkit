package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

const topologyBodyMax = 256 << 10

func MountTopology(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/topology/builtins", handleTopologyBuiltins)
	mux.HandleFunc("GET /api/topology/schema", handleTopologySchema)
	mux.HandleFunc("POST /api/topology/validate", handleTopologyValidate)
}

func handleTopologyBuiltins(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, topology.BuiltinsReport())
}

func handleTopologySchema(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, json.RawMessage(topology.JSONSchema()))
}

func handleTopologyValidate(w http.ResponseWriter, r *http.Request) {
	var req types.TopologyValidateRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, topologyBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "topology files are limited to 256 KiB", nil)
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error(), nil)
		return
	}
	opts := topology.CheckOptions{SpliceVersion: req.SpliceVersion, Strict: req.Strict}
	if req.BaseDir != "" {
		if !filepath.IsAbs(req.BaseDir) {
			writeError(w, http.StatusBadRequest, "base_dir must be an absolute path", nil)
			return
		}
		opts.Dirs = []string{filepath.Clean(req.BaseDir)}
	}
	writeJSON(w, http.StatusOK, topology.Check([]byte(req.YAML), opts))
}
