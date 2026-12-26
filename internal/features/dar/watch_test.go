package dar

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpsec"
)

func writeFile(t *testing.T, root, rel, content string, mtime time.Time) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", rel, err)
	}
	return p
}

func TestHashSources_DetectsDamlYamlChange(t *testing.T) {
	root := t.TempDir()
	base := time.Unix(1_700_000_000, 0)
	writeFile(t, root, "daml.yaml", "version: 0.1.0\nname: demo\n", base)
	writeFile(t, root, "daml/Main.daml", "module Main where\n", base)

	before, err := hashSources(root)
	if err != nil {
		t.Fatalf("hashSources (before): %v", err)
	}

	writeFile(t, root, "daml.yaml", "version: 0.2.0\nname: demo\n", base.Add(time.Minute))

	after, err := hashSources(root)
	if err != nil {
		t.Fatalf("hashSources (after): %v", err)
	}
	if before == after {
		t.Error("editing daml.yaml did not change the source hash — watch would never rebuild on a version bump")
	}
}

func TestHashSources_StillDetectsDamlChange(t *testing.T) {
	root := t.TempDir()
	base := time.Unix(1_700_000_000, 0)
	writeFile(t, root, "daml.yaml", "version: 0.1.0\n", base)
	writeFile(t, root, "daml/Main.daml", "module Main where\n", base)

	before, err := hashSources(root)
	if err != nil {
		t.Fatalf("hashSources (before): %v", err)
	}
	writeFile(t, root, "daml/Main.daml", "module Main where\n-- edit\n", base.Add(time.Minute))
	after, err := hashSources(root)
	if err != nil {
		t.Fatalf("hashSources (after): %v", err)
	}
	if before == after {
		t.Error("editing a .daml file did not change the source hash")
	}
}

func TestHashSources_IgnoresGeneratedDir(t *testing.T) {
	root := t.TempDir()
	base := time.Unix(1_700_000_000, 0)
	writeFile(t, root, "daml.yaml", "version: 0.1.0\n", base)
	writeFile(t, root, "daml/Main.daml", "module Main where\n", base)

	before, err := hashSources(root)
	if err != nil {
		t.Fatalf("hashSources (before): %v", err)
	}
	writeFile(t, root, ".daml/package-config.yaml", "generated: true\n", base.Add(time.Minute))
	writeFile(t, root, ".daml/dist/generated.daml", "module Gen where\n", base.Add(time.Minute))
	after, err := hashSources(root)
	if err != nil {
		t.Fatalf("hashSources (after): %v", err)
	}
	if before != after {
		t.Error("files under .daml/ leaked into the source hash — a build would self-retrigger")
	}
}

func TestIsWatchedSource(t *testing.T) {
	cases := map[string]bool{
		"Main.daml":     true,
		"daml.yaml":     true,
		"deps.yml":      true,
		"README.md":     false,
		"foo.dar":       false,
		"Makefile":      false,
		"daml.yaml.bak": false,
		"notes.txt":     false,
	}
	for name, want := range cases {
		if got := isWatchedSource(name); got != want {
			t.Errorf("isWatchedSource(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestWatchPublisher_PassesTheWebUIOriginCheck(t *testing.T) {
	var refused error
	received := 0
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received++
		refused = httpsec.CheckOriginAgainstHost(r.Header.Get("Origin"), r.Header.Get("Referer"), r.Host)
	}))
	defer srv.Close()
	newWatchPublisher(srv.URL+"/", "demo").emit(t.Context(), "watch_started", "", "", io.Discard)
	if received != 1 || refused != nil {
		t.Errorf("received %d events, origin check: %v", received, refused)
	}
}
