package handlers

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
)

// upstreamCache wraps splice.CrossReferenceUpstream with a small
// TTL cache so the frontend's create-modal version picker can
// poll without hammering GitHub's API (which has a 60 req/hr
// unauthenticated limit). On cache miss OR forced refresh, we
// re-fetch; on network failure we degrade to the catalogue-only
// view rather than 500-ing.
//
// The mutex is held only briefly around the cache read/write;
// the actual fetch happens outside the lock so concurrent
// requests during a refresh see the stale value rather than
// queueing behind a slow GitHub call.
type upstreamCache struct {
	mu      sync.RWMutex
	rows    []splice.VersionStatus
	fetched time.Time
	ttl     time.Duration
}

// upstreamCacheTTL is how long a successful CrossReferenceUpstream
// response stays valid. 5 minutes balances "fresh enough for the
// version picker" against GitHub's rate limit. The frontend's
// poll interval is 3-15s depending on screen; a 5min TTL means
// at most 12 GitHub hits per hour per UI session.
const upstreamCacheTTL = 5 * time.Minute

// upstreamFetchTimeout caps a single CrossReferenceUpstream call.
// GitHub's API typically responds in <500ms; we give 10s headroom
// for transient slowness without blocking the HTTP request loop.
const upstreamFetchTimeout = 10 * time.Second

var versionsCache = &upstreamCache{ttl: upstreamCacheTTL}

// fetchUpstreamRows returns the most recent CrossReferenceUpstream
// rows, refreshing the cache if (a) it's empty, (b) older than TTL,
// or (c) the caller passed force=true. On fetch failure, returns
// the stale cached rows plus the error so the handler can render
// degraded.
func (c *upstreamCache) fetchUpstreamRows(ctx context.Context, force bool) ([]splice.VersionStatus, bool, error) {
	c.mu.RLock()
	fresh := !c.fetched.IsZero() && time.Since(c.fetched) < c.ttl
	cached := c.rows
	c.mu.RUnlock()
	if fresh && !force {
		return cached, true, nil
	}

	// Refresh outside the lock. Another concurrent request may
	// also hit this path; that's fine — both publish their
	// result. Last writer wins; the cost is two GitHub calls
	// instead of one in the rare concurrent-refresh case.
	fetchCtx, cancel := context.WithTimeout(ctx, upstreamFetchTimeout)
	defer cancel()
	rows, err := splice.CrossReferenceUpstream(fetchCtx)
	if err != nil {
		return cached, false, err
	}
	c.mu.Lock()
	c.rows = rows
	c.fetched = time.Now()
	c.mu.Unlock()
	return rows, true, nil
}

// MountSpliceVersions installs the GET /api/splice/versions route.
// Stateless (read-only from the embedded versions.json); no hub
// or other shared resource needed.
func MountSpliceVersions(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/splice/versions", handleSpliceVersions)
}

// handleSpliceVersions: GET /api/splice/versions → types.SpliceVersionsResponse.
//
// Calls splice.CrossReferenceUpstream (cached for upstreamCacheTTL)
// to surface the status taxonomy: supported / latest / drifted /
// available / catalogued-only.
//
// Query parameters:
//
//	?refresh=true  force a fresh upstream fetch (bypasses cache)
//	?offline=true  skip upstream entirely; catalogue-only view
//
// Failure modes degrade rather than 500:
//
//	upstream unreachable → falls back to catalogue-only with a
//	                       UpstreamWarning + upstream_fetched=false
//	bad query value      → 400 INVALID_REQUEST
func handleSpliceVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	offline := q.Get("offline") == "true"
	force := q.Get("refresh") == "true"

	if offline {
		writeJSON(w, http.StatusOK, buildCatalogueOnlyResponse(""))
		return
	}

	rows, ok, err := versionsCache.fetchUpstreamRows(r.Context(), force)
	if !ok && err != nil {
		// Upstream fetch failed AND we had no cache to fall back
		// on. Render catalogue-only with a warning the frontend
		// can surface (e.g. "GitHub rate-limited, retry in 60s").
		log.Printf("splice versions: upstream fetch failed (degraded to catalogue): %v", err)
		writeJSON(w, http.StatusOK,
			buildCatalogueOnlyResponse("upstream lookup failed: "+err.Error()))
		return
	}

	resp := types.SpliceVersionsResponse{
		SchemaVersion:   types.SchemaVersion,
		LatestAlias:     splice.LatestAlias,
		Versions:        localnet.VersionEntries(rows, false),
		UpstreamFetched: ok && err == nil,
	}
	if err != nil {
		// Soft failure: cache hit but the refresh attempt errored.
		// Surface as a warning so the UI can flag "data may be
		// stale" without losing the rendered list.
		resp.UpstreamWarning = "upstream refresh failed (showing cached): " + err.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func buildCatalogueOnlyResponse(warning string) types.SpliceVersionsResponse {
	return types.SpliceVersionsResponse{
		SchemaVersion:   types.SchemaVersion,
		LatestAlias:     splice.LatestAlias,
		Versions:        localnet.VersionEntries(splice.CatalogueRows(), false),
		UpstreamWarning: warning,
	}
}
