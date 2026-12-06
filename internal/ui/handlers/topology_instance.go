package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/stream"
)

var (
	verifyTopologyFn   = localnet.VerifyTopology
	topologyStatusFn   = localnet.TopologyStatus
	exportTopologyFn   = localnet.ExportTopology
	runTopologyApplyFn = localnet.RunTopologyApply
)

func MountInstanceTopology(mux *http.ServeMux, hub *stream.Hub) {
	mux.HandleFunc("GET /api/instances/{name}/topology", handleInstanceTopology)
	mux.HandleFunc("POST /api/instances/{name}/topology/verify", handleTopologyVerify)
	mux.HandleFunc("GET /api/instances/{name}/topology/export", handleTopologyExport)
	if hub == nil {
		mux.HandleFunc("POST /api/instances/{name}/topology/apply", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "applying a topology needs the progress stream, which is disabled", nil)
		})
		return
	}
	mux.HandleFunc("POST /api/instances/{name}/topology/apply", handleTopologyApply(hub))
}

func handleTopologyExport(w http.ResponseWriter, r *http.Request) {
	name, ok := instanceName(w, r)
	if !ok {
		return
	}
	resp, err := exportTopologyFn(name)
	if err != nil {
		writeTopologyError(w, name, "export the topology", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func handleTopologyApply(hub *stream.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := instanceName(w, r)
		if !ok {
			return
		}
		var req types.TopologyApplyRequest
		if r.ContentLength != 0 && !decodeTopologyRequest(w, r, &req) {
			return
		}
		restart := req.ApplyRestart || req.Recreate
		switch {
		case req.ApplyRestart && req.Recreate:
			writeError(w, http.StatusBadRequest, "apply_restart and recreate exclude each other", nil)
			return
		case restart && req.Phase != "":
			writeError(w, http.StatusBadRequest, "phase re-runs one provisioning phase and cannot be combined with apply_restart or recreate", nil)
			return
		}
		dirs, ok := topologyBaseDirs(w, req.BaseDir)
		if !ok {
			return
		}
		state, err := registry.Read(name)
		switch {
		case err != nil:
			writeTopologyError(w, name, "read the instance", err)
			return
		case req.YAML == "" && (state.Topology == nil || state.Topology.Digest == ""):
			writeTopologyError(w, name, "", localnet.ErrNoTopology)
			return
		case !restart && state.Status != registry.StatusRunning:
			writeError(w, http.StatusConflict, name+" is "+string(state.Status)+"; start it before applying changes that need no restart", nil)
			return
		}
		opts := localnet.TopologyApplyOptionsFromRequest(name, req)
		if opts.Topology != nil {
			opts.Topology.Dirs = dirs
		}
		if restart {
			up := &localnet.UpOptions{Name: name, Topology: opts.Topology, ApplyRestart: req.ApplyRestart, Recreate: req.Recreate}
			startJob(w, hub, name, types.OperationUp, "topology apply (up)", func(ctx context.Context, prog localnet.Progress) int {
				return runUp(ctx, prog, up)
			})
			return
		}
		startJob(w, hub, name, types.OperationApply, "topology apply", func(ctx context.Context, prog localnet.Progress) int {
			return runTopologyApplyFn(ctx, prog, opts)
		})
	}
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
