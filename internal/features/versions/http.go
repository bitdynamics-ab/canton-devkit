package versions

import (
	"context"
	"log"
	"net/http"
	"sort"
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

type spliceVersionEntry struct {
	Tag       string `json:"tag"`
	Status    string `json:"status"`
	Major     string `json:"major"`
	Commit    string `json:"commit"`
	Note      string `json:"note,omitempty"`
	V2Capable bool   `json:"v2_capable"`
}

type spliceVersionsResponse struct {
	SchemaVersion   int                  `json:"schema_version"`
	LatestAlias     string               `json:"latest_alias"`
	Versions        []spliceVersionEntry `json:"versions"`
	UpstreamFetched bool                 `json:"upstream_fetched"`
	UpstreamWarning string               `json:"upstream_warning,omitempty"`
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

	entries := mapStatusRowsToEntries(rows)
	resp := spliceVersionsResponse{
		SchemaVersion:   types.SchemaVersion,
		LatestAlias:     splice.LatestAlias,
		Versions:        entries,
		UpstreamFetched: ok && err == nil,
	}
	if err != nil {
		resp.UpstreamWarning = "upstream refresh failed (showing cached): " + err.Error()
	}
	httpjson.WriteJSON(w, http.StatusOK, resp)
}

func mapStatusRowsToEntries(rows []splice.VersionStatus) []spliceVersionEntry {
	out := make([]spliceVersionEntry, 0, len(rows))
	for _, r := range rows {
		if r.Channel == "alpha" {
			continue
		}
		entry := spliceVersionEntry{
			Tag:       r.Tag,
			Major:     r.Major,
			Commit:    r.CataloguedCommit,
			V2Capable: splice.SupportsTokenStandardV2(r.Tag),
		}
		switch r.Status {
		case splice.StatusSupported:
			entry.Status = "supported"
		case splice.StatusDrifted:
			entry.Status = "drifted"
			entry.Commit = r.CataloguedCommit
			entry.Note = "catalogue pin " + shortNoteCommit(r.CataloguedCommit) +
				" differs from upstream " + shortNoteCommit(r.UpstreamCommit) +
				" — re-review before re-using this tag"
		case splice.StatusAvailable:
			entry.Status = "available"
			entry.Commit = r.UpstreamCommit
			entry.Note = "run scripts/add-splice-version.sh " + r.Tag +
				" to adopt"
		case splice.StatusCataloguedOnly:
			entry.Status = "catalogued-only"
			entry.Note = "upstream no longer has this tag — kept for reproducibility"
		default:
			entry.Status = "supported"
		}
		if r.Tag == splice.LatestAlias {
			if entry.Status == "supported" {
				entry.Status = "latest"
			}
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		return compareVersionTagsDesc(out[i].Tag, out[j].Tag)
	})
	return out
}

func buildCatalogueOnlyResponse(warning string) spliceVersionsResponse {
	entries := make([]spliceVersionEntry, 0, len(splice.SupportedVersions))
	for tag, v := range splice.SupportedVersions {
		if v.IsAlpha() {
			continue
		}
		entry := spliceVersionEntry{
			Tag:       tag,
			Status:    "supported",
			Major:     v.Major,
			Commit:    v.Commit,
			V2Capable: splice.SupportsTokenStandardV2(tag),
		}
		if tag == splice.LatestAlias {
			entry.Status = "latest"
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		return compareVersionTagsDesc(entries[i].Tag, entries[j].Tag)
	})
	return spliceVersionsResponse{
		SchemaVersion:   types.SchemaVersion,
		LatestAlias:     splice.LatestAlias,
		Versions:        entries,
		UpstreamFetched: false,
		UpstreamWarning: warning,
	}
}

func shortNoteCommit(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func compareVersionTagsDesc(a, b string) bool {
	aSeg := splitDot(a)
	bSeg := splitDot(b)
	for i := 0; i < len(aSeg) && i < len(bSeg); i++ {
		an, aIsNum := parseUint(aSeg[i])
		bn, bIsNum := parseUint(bSeg[i])
		if aIsNum && bIsNum {
			if an != bn {
				return an > bn
			}
			continue
		}
		if aSeg[i] != bSeg[i] {
			return aSeg[i] > bSeg[i]
		}
	}
	return len(aSeg) > len(bSeg)
}

func splitDot(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}

func parseUint(s string) (uint64, bool) {
	if len(s) == 0 {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + uint64(c-'0')
	}
	return n, true
}
