package doctor

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

var runPreflightFn = preflight.Run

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

	var needs types.LocalNetConfigMemory
	for name, bytes := range map[string]*uint64{
		"min_memory_bytes":         &needs.MinBytes,
		"recommended_memory_bytes": &needs.RecommendedBytes,
	} {
		raw := r.URL.Query().Get(name)
		if raw == "" {
			continue
		}
		if *bytes, err = strconv.ParseUint(raw, 10, 64); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				name+" must be a number of bytes: "+raw,
				"pass the memory of the plan from POST /api/config/plan")
			return
		}
	}

	httpjson.WriteJSON(w, http.StatusOK, runPreflightFn(r.Context(), v, needs))
}
