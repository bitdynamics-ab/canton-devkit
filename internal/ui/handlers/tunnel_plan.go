package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/remote/tunnel"
)

var tunnelPlanFn = localnet.TunnelPlan

func MountTunnelPlan(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/tunnel-plan", handleTunnelPlan)
}

func handleTunnelPlan(w http.ResponseWriter, r *http.Request) {
	name, ok := instanceName(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	target := tunnel.Target{Destination: q.Get("ssh"), IdentityFile: q.Get("identity_file")}
	if raw := q.Get("ssh_port"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "ssh_port is not a number", err)
			return
		}
		target.Port = port
	}
	if err := target.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	plan, err := tunnelPlanFn(name, target)
	switch {
	case errors.Is(err, registry.ErrNotFound):
		writeErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, "instance "+name+" not registered")
	case errors.Is(err, localnet.ErrNoPorts):
		writeError(w, http.StatusConflict, name+" has no published ports yet; start it first", nil)
	case err != nil:
		writeError(w, http.StatusInternalServerError, "plan the tunnel", err)
	default:
		writeJSON(w, http.StatusOK, plan)
	}
}
