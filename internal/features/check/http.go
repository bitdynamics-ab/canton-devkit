package check

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func Mount(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/instances/{name}/check", handleCheck(deps))
}

func handleCheck(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
			return
		}
		format, ok := check.ResponseFormat(w, r)
		if !ok {
			return
		}
		query := r.URL.Query()
		report, err := deps.CollectCheck(r.Context(), name, check.Request{Only: check.Selectors(query["only"]), Skip: check.Selectors(query["skip"])})
		switch {
		case errors.Is(err, registry.ErrNotFound):
			httpjson.WriteErrorWithCode(w, http.StatusNotFound, httpjson.ErrCodeNotFound, "instance "+name+" not registered")
		case check.BadSelection(err):
			httpjson.WriteError(w, http.StatusBadRequest, err.Error(), nil)
		case err != nil:
			httpjson.WriteError(w, http.StatusInternalServerError, "run the checks", err)
		default:
			check.Respond(w, format, reportTitle, report)
		}
	}
}
