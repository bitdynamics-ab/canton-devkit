package participants

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/participants", handleParticipantsList)
}

func handleParticipantsList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound, httpjson.ErrCodeNotFound, "instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, report(state))
}
