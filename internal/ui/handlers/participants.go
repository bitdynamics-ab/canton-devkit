package handlers

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func MountParticipants(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/participants", handleParticipantsList)
}

func handleParticipantsList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			writeErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, "instance "+name+" not registered")
			return
		}
		writeError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	writeJSON(w, http.StatusOK, localnet.ParticipantsReport(state))
}
