package splice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

var ErrUncuratedTag = errors.New("tag is not in the curated DevKit catalogue")

var upstreamTagRefEndpoint = "https://api.github.com/repos/canton-network/splice/git/refs/tags/"

var tagMajorRE = regexp.MustCompile(`^v?(\d+\.\d+)`)

func majorFromTag(tag string) string {
	m := tagMajorRE.FindStringSubmatch(tag)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

type ResolvedVersionCache struct {
	SchemaVersion int               `json:"schema_version"`
	Entries       []ResolvedVersion `json:"entries"`
}

type ResolvedVersion struct {
	Version
	ResolvedAt time.Time `json:"resolved_at"`
}

const ResolvedCacheSchemaVersion = 1

func ResolvedCachePath() string {
	return filepath.Join(CacheRoot(), "resolved-versions.json")
}

func ReadResolvedCache() (*ResolvedVersionCache, error) {
	data, err := os.ReadFile(ResolvedCachePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &ResolvedVersionCache{SchemaVersion: ResolvedCacheSchemaVersion}, nil
		}
		return nil, fmt.Errorf("read resolved-versions cache: %w", err)
	}
	var c ResolvedVersionCache
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ResolvedCachePath(), err)
	}
	if c.SchemaVersion > ResolvedCacheSchemaVersion {
		return nil, fmt.Errorf("%s: schema_version %d newer than this DevKit's %d — upgrade canton-devkit",
			ResolvedCachePath(), c.SchemaVersion, ResolvedCacheSchemaVersion)
	}
	return &c, nil
}

func WriteResolvedCache(c *ResolvedVersionCache) error {
	if c == nil {
		return errors.New("nil cache")
	}
	if c.SchemaVersion == 0 {
		c.SchemaVersion = ResolvedCacheSchemaVersion
	}
	sort.Slice(c.Entries, func(i, j int) bool { return c.Entries[i].Tag < c.Entries[j].Tag })

	path := ResolvedCachePath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir cache root: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal cache: %w", err)
	}

	tmp, err := os.CreateTemp(dir, "resolved-versions-*.tmp")
	if err != nil {
		return fmt.Errorf("create tmp cache: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write tmp cache: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod tmp cache: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync tmp cache: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close tmp cache: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename cache: %w", err)
	}
	committed = true
	return nil
}

func (c *ResolvedVersionCache) LookupResolved(tag string) (ResolvedVersion, bool) {
	if c == nil {
		return ResolvedVersion{}, false
	}
	for _, e := range c.Entries {
		if e.Tag == tag {
			return e, true
		}
	}
	return ResolvedVersion{}, false
}

func (c *ResolvedVersionCache) Upsert(r ResolvedVersion) {
	for i := range c.Entries {
		if c.Entries[i].Tag == r.Tag {
			c.Entries[i] = r
			return
		}
	}
	c.Entries = append(c.Entries, r)
}

func ResolveForOperation(tag string) (Version, error) {
	if v, err := Resolve(tag); err == nil {
		return v, nil
	}
	if cache, err := ReadResolvedCache(); err == nil {
		if hit, ok := cache.LookupResolved(tag); ok {
			return hit.Version, nil
		}
	}
	if major := majorFromTag(tag); major != "" {
		return Version{Tag: tag, Major: major}, nil
	}
	return Version{}, fmt.Errorf("cannot operate instance: version %q is neither curated, "+
		"cached, nor a recognisable Splice tag (expected v?N.N.…)", tag)
}

func ResolveUpstream(ctx context.Context, tag string) (Version, error) {
	cache, _ := ReadResolvedCache()
	if cache != nil {
		if hit, ok := cache.LookupResolved(tag); ok {
			return hit.Version, nil
		}
	}

	major := majorFromTag(tag)
	if major == "" {
		return Version{}, fmt.Errorf("resolve %q: it is not in the DevKit catalogue and is not a Splice release tag such as %s", tag, LatestAlias)
	}
	commit, err := lookupTagCommit(ctx, tag)
	if err != nil {
		return Version{}, fmt.Errorf("resolve %q upstream: %w", tag, err)
	}
	v := Version{
		Tag:        tag,
		Commit:     commit,
		ContentSHA: "",
		Major:      major,
	}
	if cache != nil {
		cache.Upsert(ResolvedVersion{Version: v, ResolvedAt: time.Now().UTC()})
		_ = WriteResolvedCache(cache)
	}
	return v, nil
}

func ResolveOrUpstream(ctx context.Context, requested string, allowUncurated bool) (Version, bool, error) {
	v, err := Resolve(requested)
	if err == nil {
		return v, false, nil
	}
	if !errors.Is(err, ErrUncuratedTag) {
		return Version{}, false, err
	}
	if !allowUncurated {
		return Version{}, false, fmt.Errorf("%w. Pass --allow-uncurated to resolve uncurated tags against the upstream Splice repository", err)
	}
	if requested == "" || requested == "latest" {
		requested = LatestAlias
	}
	v, err = ResolveUpstream(ctx, requested)
	if err != nil {
		return Version{}, false, err
	}
	return v, true, nil
}

func lookupTagCommit(ctx context.Context, tag string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, upstreamHTTPTimeout)
	defer cancel()

	url := upstreamTagRefEndpoint + tag
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "canton-devkit/upstream-resolve")
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("tag %q not found upstream (404)", tag)
	}
	if resp.StatusCode == http.StatusForbidden {
		return "", fmt.Errorf("GET %s: HTTP 403 (rate limited or auth required); "+
			"anonymous GitHub API allows 60 req/hour per IP", url)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("GET %s: HTTP %d: %s", url, resp.StatusCode, string(body))
	}

	var ref struct {
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
			URL  string `json:"url"`
		} `json:"object"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ref); err != nil {
		return "", fmt.Errorf("decode ref: %w", err)
	}
	if ref.Object.SHA == "" {
		return "", fmt.Errorf("GET %s: empty SHA in response", url)
	}
	if ref.Object.Type == "commit" {
		return ref.Object.SHA, nil
	}
	if ref.Object.URL == "" {
		return "", fmt.Errorf("annotated tag %q missing object.url", tag)
	}
	return derefAnnotatedTag(ctx, ref.Object.URL)
}

func derefAnnotatedTag(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "canton-devkit/upstream-resolve")
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("GET %s: HTTP %d: %s", url, resp.StatusCode, string(body))
	}
	var ann struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ann); err != nil {
		return "", fmt.Errorf("decode annotated tag: %w", err)
	}
	if ann.Object.SHA == "" {
		return "", fmt.Errorf("GET %s: empty SHA in annotated-tag object", url)
	}
	return ann.Object.SHA, nil
}
