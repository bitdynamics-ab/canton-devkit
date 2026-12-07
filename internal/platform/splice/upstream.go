package splice

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

type UpstreamTag struct {
	Tag    string `json:"name"`
	Commit string
}

var upstreamTagsEndpoint = "https://api.github.com/repos/canton-network/splice/tags"

var upstreamHTTPTimeout = 10 * time.Second

func ListUpstreamTags(ctx context.Context) ([]UpstreamTag, error) {
	ctx, cancel := context.WithTimeout(ctx, upstreamHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstreamTagsEndpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "canton-devkit/upstream-discovery")
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", upstreamTagsEndpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("GET %s: HTTP 403 (rate limited or auth required); "+
			"anonymous GitHub API allows 60 req/hour per IP", upstreamTagsEndpoint)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GET %s: HTTP %d: %s",
			upstreamTagsEndpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var raw []struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	out := make([]UpstreamTag, 0, len(raw))
	for _, e := range raw {
		out = append(out, UpstreamTag{Tag: e.Name, Commit: e.Commit.SHA})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag > out[j].Tag })
	return out, nil
}

type CatalogueStatus int

const (
	StatusSupported CatalogueStatus = iota
	StatusDrifted
	StatusAvailable
	StatusCataloguedOnly
)

func (s CatalogueStatus) String() string {
	switch s {
	case StatusSupported:
		return "supported"
	case StatusDrifted:
		return "drifted"
	case StatusAvailable:
		return "available"
	case StatusCataloguedOnly:
		return "catalogued-only"
	}
	return "unknown"
}

func (s CatalogueStatus) MarshalJSON() ([]byte, error) {
	return []byte(`"` + s.String() + `"`), nil
}

type VersionStatus struct {
	Tag              string
	Status           CatalogueStatus
	CataloguedCommit string
	UpstreamCommit   string
	Major            string
	Channel          string
	ImageRepo        string
}

func CrossReferenceUpstream(ctx context.Context) ([]VersionStatus, error) {
	upstream, err := ListUpstreamTags(ctx)
	if err != nil {
		return nil, err
	}
	byTag := make(map[string]string, len(upstream))
	for _, u := range upstream {
		byTag[u.Tag] = u.Commit
	}
	seen := make(map[string]bool)
	var out []VersionStatus
	for tag, v := range SupportedVersions {
		seen[tag] = true
		ucommit, ok := byTag[tag]
		switch {
		case !ok:
			out = append(out, VersionStatus{Tag: tag, Status: StatusCataloguedOnly, CataloguedCommit: v.Commit, Major: v.Major, Channel: v.Channel, ImageRepo: v.ImageRepo})
		case ucommit != v.Commit:
			out = append(out, VersionStatus{Tag: tag, Status: StatusDrifted, CataloguedCommit: v.Commit, UpstreamCommit: ucommit, Major: v.Major, Channel: v.Channel, ImageRepo: v.ImageRepo})
		default:
			out = append(out, VersionStatus{Tag: tag, Status: StatusSupported, CataloguedCommit: v.Commit, UpstreamCommit: ucommit, Major: v.Major, Channel: v.Channel, ImageRepo: v.ImageRepo})
		}
	}
	for _, u := range upstream {
		if seen[u.Tag] {
			continue
		}
		out = append(out, VersionStatus{Tag: u.Tag, Status: StatusAvailable, UpstreamCommit: u.Commit})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag > out[j].Tag })
	return out, nil
}
