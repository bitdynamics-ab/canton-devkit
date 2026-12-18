package splice

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMajorFromTag(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"0.6.5", "0.6"},
		{"v0.6.5", "0.6"},
		{"0.7.0-alpha.4", "0.7"},
		{"0.10.1", "0.10"},
		{"0.11.0", "0.11"},
		{"0.12.0-rc.1", "0.12"},
		{"v1.0.0-rc.1", "1.0"},
		{"main", ""},
		{"", ""},
		{"latest", ""},
	}
	for _, c := range cases {
		if got := majorFromTag(c.in); got != c.want {
			t.Errorf("majorFromTag(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestResolvedCache_RoundTrip(t *testing.T) {
	withTempCache(t)

	c := &ResolvedVersionCache{
		Entries: []ResolvedVersion{
			{Version: Version{Tag: "0.7.0-alpha.4", Commit: "abc123", Major: "0.7"}},
			{Version: Version{Tag: "0.7.0-alpha.5", Commit: "def456", Major: "0.7"}},
		},
	}
	if err := WriteResolvedCache(c); err != nil {
		t.Fatalf("WriteResolvedCache: %v", err)
	}
	got, err := ReadResolvedCache()
	if err != nil {
		t.Fatalf("ReadResolvedCache: %v", err)
	}
	if len(got.Entries) != 2 {
		t.Fatalf("entries: got %d want 2", len(got.Entries))
	}
	hit, ok := got.LookupResolved("0.7.0-alpha.4")
	if !ok || hit.Commit != "abc123" {
		t.Errorf("LookupResolved miss or wrong commit: hit=%+v ok=%v", hit, ok)
	}
}

func TestResolvedCache_MissingFile(t *testing.T) {
	withTempCache(t)
	got, err := ReadResolvedCache()
	if err != nil {
		t.Fatalf("expected nil err on missing file, got %v", err)
	}
	if got == nil || len(got.Entries) != 0 {
		t.Errorf("expected empty cache, got %+v", got)
	}
}

func TestResolveUpstream_HitsCacheOnSecondCall(t *testing.T) {
	withTempCache(t)

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if !strings.HasSuffix(r.URL.Path, "/0.7.0-alpha.4") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, `{"object":{"type":"commit","sha":"abcabcabc"}}`)
	}))
	defer srv.Close()

	origEndpoint := upstreamTagRefEndpoint
	upstreamTagRefEndpoint = srv.URL + "/repos/canton-network/splice/git/refs/tags/"
	defer func() { upstreamTagRefEndpoint = origEndpoint }()

	v, err := ResolveUpstream(context.Background(), "0.7.0-alpha.4")
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if v.Commit != "abcabcabc" || v.Major != "0.7" || v.ContentSHA != "" {
		t.Errorf("first call returned %+v", v)
	}
	if hits != 1 {
		t.Errorf("first call hits: got %d want 1", hits)
	}

	v2, err := ResolveUpstream(context.Background(), "0.7.0-alpha.4")
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if v2.Commit != "abcabcabc" {
		t.Errorf("second call commit mismatch: %+v", v2)
	}
	if hits != 1 {
		t.Errorf("second call should hit cache, but server hits incremented to %d", hits)
	}
}

func TestResolveUpstream_404PropagatesCleanly(t *testing.T) {
	withTempCache(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()
	origEndpoint := upstreamTagRefEndpoint
	upstreamTagRefEndpoint = srv.URL + "/repos/canton-network/splice/git/refs/tags/"
	defer func() { upstreamTagRefEndpoint = origEndpoint }()

	_, err := ResolveUpstream(context.Background(), "0.99.99-nope")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected error to mention 'not found', got %v", err)
	}
}

func TestResolveOrUpstream_DefaultPathOnlyCurated(t *testing.T) {
	withTempCache(t)

	origEndpoint := upstreamTagRefEndpoint
	upstreamTagRefEndpoint = "http://127.0.0.1:1/should-never-be-hit/"
	defer func() { upstreamTagRefEndpoint = origEndpoint }()

	_, fromUpstream, err := ResolveOrUpstream(context.Background(), "0.99.0-rc1", false)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if fromUpstream {
		t.Error("default path must not return fromUpstream=true")
	}
	if !errors.Is(err, ErrUncuratedTag) {
		t.Errorf("expected ErrUncuratedTag, got %v", err)
	}
	if !strings.Contains(err.Error(), "--allow-uncurated") {
		t.Errorf("error should hint at --allow-uncurated, got %v", err)
	}
}

func TestResolveOrUpstream_OptInFallsThrough(t *testing.T) {
	withTempCache(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"object":{"type":"commit","sha":"fff111"}}`)
	}))
	defer srv.Close()
	origEndpoint := upstreamTagRefEndpoint
	upstreamTagRefEndpoint = srv.URL + "/repos/canton-network/splice/git/refs/tags/"
	defer func() { upstreamTagRefEndpoint = origEndpoint }()

	v, fromUpstream, err := ResolveOrUpstream(context.Background(), "0.7.0-alpha.4", true)
	if err != nil {
		t.Fatalf("ResolveOrUpstream: %v", err)
	}
	if !fromUpstream {
		t.Error("expected fromUpstream=true on uncurated opt-in path")
	}
	if v.Commit != "fff111" {
		t.Errorf("got commit %q want fff111", v.Commit)
	}
}

func TestResolveOrUpstream_CuratedTagSkipsNetwork(t *testing.T) {
	withTempCache(t)

	origEndpoint := upstreamTagRefEndpoint
	upstreamTagRefEndpoint = "http://127.0.0.1:1/should-never-be-hit/"
	defer func() { upstreamTagRefEndpoint = origEndpoint }()

	tag := LatestAlias
	v, fromUpstream, err := ResolveOrUpstream(context.Background(), tag, true)
	if err != nil {
		t.Fatalf("ResolveOrUpstream(curated): %v", err)
	}
	if fromUpstream {
		t.Error("curated tag should return fromUpstream=false")
	}
	if v.Tag != tag {
		t.Errorf("tag: got %q want %q", v.Tag, tag)
	}
}

func TestResolveForOperation_ThreeTiers(t *testing.T) {
	withTempCache(t)

	if v, err := ResolveForOperation(LatestAlias); err != nil || v.Tag != LatestAlias {
		t.Errorf("curated: got (%+v, %v), want tag %q", v, err, LatestAlias)
	}

	c := &ResolvedVersionCache{Entries: []ResolvedVersion{
		{Version: Version{Tag: "0.7.0-alpha.4", Commit: "abc123", Major: "0.7"}},
	}}
	if err := WriteResolvedCache(c); err != nil {
		t.Fatal(err)
	}
	v, err := ResolveForOperation("0.7.0-alpha.4")
	if err != nil || v.Major != "0.7" || v.Commit != "abc123" {
		t.Errorf("cached: got (%+v, %v), want Major 0.7 commit abc123", v, err)
	}

	v, err = ResolveForOperation("0.10.0-rc.1")
	if err != nil || v.Major != "0.10" {
		t.Errorf("inferred: got (%+v, %v), want Major 0.10", v, err)
	}

	if _, err := ResolveForOperation("not-a-version"); err == nil {
		t.Error("expected error for an unparseable version tag")
	}
}

func withTempCache(t *testing.T) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	if got := filepath.Dir(ResolvedCachePath()); !strings.HasPrefix(got, tmp) {
		t.Fatalf("HOME override didn't take effect: cache path %q does not start with %q", got, tmp)
	}
	_ = os.Remove(ResolvedCachePath())
}
