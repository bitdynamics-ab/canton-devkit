package config

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func instanceName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return "", false
	}
	return name, true
}

func writeInstanceError(w http.ResponseWriter, name, action string, err error) {
	switch {
	case errors.Is(err, registry.ErrNotFound):
		httpjson.WriteErrorWithCode(w, http.StatusNotFound, httpjson.ErrCodeNotFound, "instance "+name+" not registered")
	case errors.Is(err, localnetconfig.ErrNotFromFile), errors.Is(err, localnetconfig.ErrNotApplied), errors.Is(err, localnetconfig.ErrNoImplicit):
		httpjson.WriteError(w, http.StatusConflict, name+": "+err.Error(), nil)
	case check.BadSelection(err):
		httpjson.WriteError(w, http.StatusConflict, name+": its LocalNet config declares nothing to verify", nil)
	default:
		httpjson.WriteError(w, http.StatusInternalServerError, action, err)
	}
}

func handleStatus(w http.ResponseWriter, r *http.Request) {
	name, ok := instanceName(w, r)
	if !ok {
		return
	}
	resp, err := statusOf(name)
	if err != nil {
		writeInstanceError(w, name, "read the LocalNet config", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, resp)
}

func handleExport(w http.ResponseWriter, r *http.Request) {
	name, ok := instanceName(w, r)
	if !ok {
		return
	}
	resp, err := exportOf(name)
	if err != nil {
		writeInstanceError(w, name, "export the LocalNet config", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, resp)
}

func handleVerify(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := instanceName(w, r)
		if !ok {
			return
		}
		format, ok := check.ResponseFormat(w, r)
		if !ok {
			return
		}
		var req types.LocalNetConfigVerifyRequest
		if r.ContentLength != 0 && !decodeRequest(w, r, &req) {
			return
		}
		report, err := deps.VerifyConfig(r.Context(), name, check.Request{StrictBalances: req.StrictBalances, StrictVetting: req.StrictVetting})
		if err != nil && report.SchemaVersion == 0 {
			writeInstanceError(w, name, "verify the instance", err)
			return
		}
		check.Respond(w, format, verifyTitle, report)
	}
}
