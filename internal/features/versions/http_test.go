package versions

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestMount_ListsCuratedCatalogue(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux)

	req := httptest.NewRequest(http.MethodGet,
		"/api/splice/versions?offline=true", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var resp spliceVersionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	wantVersions := 0
	for _, v := range splice.SupportedVersions {
		if !v.IsAlpha() {
			wantVersions++
		}
	}
	if len(resp.Versions) != wantVersions {
		t.Errorf("versions length = %d, want %d (one per stable curated entry)",
			len(resp.Versions), wantVersions)
	}

	gotTags := make(map[string]spliceVersionEntry, len(resp.Versions))
	for _, v := range resp.Versions {
		gotTags[v.Tag] = v
	}
	for tag, v := range splice.SupportedVersions {
		if v.IsAlpha() {
			if _, ok := gotTags[tag]; ok {
				t.Errorf("legacy alpha entry %q should not appear in the UI catalogue", tag)
			}
			continue
		}
		got, ok := gotTags[tag]
		if !ok {
			t.Errorf("missing entry for tag %q", tag)
			continue
		}
		if got.Commit != v.Commit {
			t.Errorf("tag %q: commit = %q, want %q", tag, got.Commit, v.Commit)
		}
		if got.Major != v.Major {
			t.Errorf("tag %q: major = %q, want %q", tag, got.Major, v.Major)
		}
	}
}

func TestMount_LatestAliasFlaggedSeparately(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/splice/versions?offline=true", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	var resp spliceVersionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if resp.LatestAlias != splice.LatestAlias {
		t.Errorf("latest_alias = %q, want %q", resp.LatestAlias, splice.LatestAlias)
	}

	for _, v := range resp.Versions {
		if v.Tag == splice.LatestAlias {
			if v.Status != "latest" {
				t.Errorf("latest tag %q status = %q, want 'latest'", v.Tag, v.Status)
			}
		} else {
			if v.Status != "supported" {
				t.Errorf("non-latest tag %q status = %q, want 'supported'", v.Tag, v.Status)
			}
		}
	}
}

func TestCompareVersionTagsDesc_SortsNewestFirst(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.6.4", "0.6.3", true},
		{"0.6.4", "0.5.18", true},
		{"0.4.12", "0.4.2", true},
		{"0.6.10", "0.6.9", true},
		{"0.6.0", "0.5.99", true},
		{"0.6.4", "0.6.4", false},
		{"0.5.3", "0.6.0", false},
	}
	for _, tc := range cases {
		got := compareVersionTagsDesc(tc.a, tc.b)
		if got != tc.want {
			t.Errorf("compareVersionTagsDesc(%q, %q) = %v, want %v",
				tc.a, tc.b, got, tc.want)
		}
	}
}

func TestMount_CarriesSchemaVersion(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux)
	req := httptest.NewRequest(http.MethodGet,
		"/api/splice/versions?offline=true", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := raw["schema_version"]; !ok {
		t.Error("response missing schema_version field")
	}
}

func TestMount_OfflineFlag_ProducesCatalogueOnly(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux)
	req := httptest.NewRequest(http.MethodGet,
		"/api/splice/versions?offline=true", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var resp spliceVersionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.UpstreamFetched {
		t.Error("?offline=true must set upstream_fetched=false")
	}
	for _, v := range resp.Versions {
		if v.Status != "supported" && v.Status != "latest" {
			t.Errorf("offline mode produced status %q for tag %q; expected supported|latest only",
				v.Status, v.Tag)
		}
	}
}

func TestBuildCatalogueOnlyResponse_TokenStandardV2Capability(t *testing.T) {
	resp := buildCatalogueOnlyResponse("")
	got := make(map[string]bool, len(resp.Versions))
	for _, v := range resp.Versions {
		got[v.Tag] = v.V2Capable
	}
	for _, tag := range []string{"0.5.18", "0.6.10"} {
		if got[tag] {
			t.Errorf("%s marked V2-capable before the 0.6.11 release", tag)
		}
	}
	for _, tag := range []string{"0.6.11", "0.6.12"} {
		if !got[tag] {
			t.Errorf("%s not marked V2-capable", tag)
		}
	}
	if _, ok := got["token-standard-v2"]; ok {
		t.Error("legacy token-standard-v2 alpha entry should not appear offline")
	}
}

func TestMount_ResponseShapeStable(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux)
	req := httptest.NewRequest(http.MethodGet,
		"/api/splice/versions?offline=true", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, k := range []string{
		"schema_version", "latest_alias", "versions", "upstream_fetched",
	} {
		if _, ok := raw[k]; !ok {
			t.Errorf("response missing required field %q", k)
		}
	}
}
