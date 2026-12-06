package handlers

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

var (
	verifyTopologyFn = localnet.VerifyTopology
	topologyStatusFn = localnet.TopologyStatus
)

func MountInstanceTopology(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/topology", handleInstanceTopology)
	mux.HandleFunc("POST /api/instances/{name}/topology/verify", handleTopologyVerify)
}

func instanceName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid instance name", err)
		return "", false
	}
	return name, true
}

func writeTopologyError(w http.ResponseWriter, name, action string, err error) {
	var unknown *check.UnknownSelectorError
	switch {
	case errors.Is(err, registry.ErrNotFound):
		writeErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, "instance "+name+" not registered")
	case errors.Is(err, localnet.ErrNoTopology):
		writeError(w, http.StatusConflict, name+" was not created from a topology file", nil)
	case errors.As(err, &unknown):
		writeError(w, http.StatusConflict, "the saved topology plan declares nothing to verify", nil)
	default:
		writeError(w, http.StatusInternalServerError, action, err)
	}
}

func handleInstanceTopology(w http.ResponseWriter, r *http.Request) {
	name, ok := instanceName(w, r)
	if !ok {
		return
	}
	resp, err := topologyStatusFn(name)
	if err != nil {
		writeTopologyError(w, name, "read the topology", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func handleTopologyVerify(w http.ResponseWriter, r *http.Request) {
	name, ok := instanceName(w, r)
	if !ok {
		return
	}
	var req types.TopologyVerifyRequest
	if r.ContentLength != 0 && !decodeTopologyRequest(w, r, &req) {
		return
	}
	report, err := verifyTopologyFn(r.Context(), name, localnet.CheckRequest{StrictBalances: req.StrictBalances, StrictVetting: req.StrictVetting})
	if err != nil && report.SchemaVersion == 0 {
		writeTopologyError(w, name, "verify the topology", err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
