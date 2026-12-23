package doctor

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func handlePreflight(w http.ResponseWriter, r *http.Request) {
	version := r.URL.Query().Get("version")
	v, err := splice.Resolve(version)
	if err != nil {
		if errors.Is(err, splice.ErrUncuratedTag) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"unknown splice version: "+version,
				"call GET /api/splice/versions for the curated list")
			return
		}
		httpjson.WriteError(w, http.StatusBadRequest, "resolve splice version", err)
		return
	}

	report := preflight.Run(r.Context(), v, types.LocalNetConfigMemory{})
	httpjson.WriteJSON(w, http.StatusOK, report)
}
