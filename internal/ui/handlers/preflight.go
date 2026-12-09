package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

// MountPreflight installs GET /api/preflight.
//
// The endpoint runs the same `docker.RunPreflight` gate that
// `localnet up` and `localnet doctor` use, but with the
// per-Splice-version memory threshold from the curated catalogue.
// Web UI calls it before posting POST /api/instances so a user
// on a host that can't satisfy Splice 0.6.4's ~8 GiB Docker
// memory floor sees a blocker dialog BEFORE the multi-minute
// bring-up — instead of waiting for `wait_healthy` to time out
// because the canton container OOM-loops.
//
// handleCreate runs the same check server-side so a client that
// skips the preflight call (or races a memory-pressure event)
// still gets a 422 with the same shape, not a useless 202 that
// then crashes mid-bring-up.
func MountPreflight(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/preflight", handlePreflight)
}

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

	report := runPreflightForVersion(r.Context(), v)
	httpjson.WriteJSON(w, http.StatusOK, report)
}

// resolveForGate resolves the version handleCreate should feed to the
// synchronous preflight gate. Curated tags resolve offline via
// splice.Resolve. When allowUncurated is set and the tag is uncurated,
// it falls through to ResolveOrUpstream so the gate still gets a
// Major-tagged Version (and thus the Major-aware memory floor) — this
// is what lets the UI refuse an under-provisioned host BEFORE the 202
// for uncurated bring-ups, matching the CLI.
//
// Returns ok=false when no Version could be resolved (unknown curated
// tag, or an upstream lookup that failed); the caller decides whether
// that's a hard 400 (curated path) or a soft defer-to-RunUp (uncurated
// path). It's a package var so handler tests can stub the network hop.
var resolveForGate = func(ctx context.Context, requested string, allowUncurated bool) (splice.Version, bool) {
	v, _, err := splice.ResolveOrUpstream(ctx, requested, allowUncurated)
	if err != nil {
		return splice.Version{}, false
	}
	return v, true
}

var runPreflightForVersion = preflight.Run
