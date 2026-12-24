package lifecycle

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func handleList(w http.ResponseWriter, r *http.Request) {
	idx, err := registry.ReadIndex()
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "read registry index", err)
		return
	}
	_, resp, warning := collectListRows(r.Context(), idx)
	resp.Warning = warning
	httpjson.WriteJSON(w, http.StatusOK, resp)
}

func handleDetail(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	inst, err := CollectStatus(r.Context(), name, true)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteError(w, http.StatusNotFound, "instance not registered", err)
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, inst)
}
