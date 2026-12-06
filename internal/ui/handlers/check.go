package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

var collectCheckFn = localnet.CollectCheck

func MountCheck(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/check", handleCheck)
}

func selectors(r *http.Request, key string) []string {
	var out []string
	for _, v := range r.URL.Query()[key] {
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func handleCheck(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	report, err := collectCheckFn(r.Context(), name, localnet.CheckRequest{Only: selectors(r, "only"), Skip: selectors(r, "skip")})
	var unknown *check.UnknownSelectorError
	switch {
	case errors.Is(err, registry.ErrNotFound):
		writeErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, "instance "+name+" not registered")
		return
	case errors.As(err, &unknown):
		writeError(w, http.StatusBadRequest, "unknown check", err)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "run the checks", err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
