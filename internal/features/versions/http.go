package versions

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type upstreamCache struct {
	mu      sync.RWMutex
	rows    []splice.VersionStatus
	fetched time.Time
	ttl     time.Duration
}

const upstreamCacheTTL = 5 * time.Minute

const upstreamFetchTimeout = 10 * time.Second

var versionsCache = &upstreamCache{ttl: upstreamCacheTTL}

func (c *upstreamCache) fetchUpstreamRows(ctx context.Context, force bool) ([]splice.VersionStatus, bool, error) {
	c.mu.RLock()
	fresh := !c.fetched.IsZero() && time.Since(c.fetched) < c.ttl
	cached := c.rows
	c.mu.RUnlock()
	if fresh && !force {
		return cached, true, nil
	}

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

func Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/splice/versions", handleSpliceVersions)
}

func handleSpliceVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	offline := q.Get("offline") == "true"
	force := q.Get("refresh") == "true"

	if offline {
		httpjson.WriteJSON(w, http.StatusOK, buildCatalogueOnlyResponse(""))
		return
	}

	rows, ok, err := versionsCache.fetchUpstreamRows(r.Context(), force)
	if !ok && err != nil {
		log.Printf("splice versions: upstream fetch failed (degraded to catalogue): %v", err)
		httpjson.WriteJSON(w, http.StatusOK,
			buildCatalogueOnlyResponse("upstream lookup failed: "+err.Error()))
		return
	}

	resp := types.SpliceVersionsResponse{
		SchemaVersion:   types.SchemaVersion,
		LatestAlias:     splice.LatestAlias,
		Versions:        splice.VersionEntries(rows, false),
		UpstreamFetched: ok && err == nil,
	}
	if err != nil {
		resp.UpstreamWarning = "upstream refresh failed (showing cached): " + err.Error()
	}
	httpjson.WriteJSON(w, http.StatusOK, resp)
}

func buildCatalogueOnlyResponse(warning string) types.SpliceVersionsResponse {
	return types.SpliceVersionsResponse{
		SchemaVersion:   types.SchemaVersion,
		LatestAlias:     splice.LatestAlias,
		Versions:        splice.VersionEntries(splice.CatalogueRows(), false),
		UpstreamWarning: warning,
	}
}
