package dar

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpsec"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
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

func TestWatchPublisher_PassesUIOriginCheck(t *testing.T) {
	hub := stream.New()
	events, cancel := hub.Subscribe(WatchTopic("demo", ""))
	defer cancel()

	publish := handleDARWatchPublish(hub)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := httpsec.CheckOriginAgainstHost(r.Header.Get("Origin"), r.Header.Get("Referer"), r.Host); err != nil {
			http.Error(w, "forbidden: "+err.Error(), http.StatusForbidden)
			return
		}
		publish(w, r)
	}))
	defer srv.Close()

	var errw bytes.Buffer
	newWatchPublisher(srv.URL+"/", "demo").emit(context.Background(), "watch_started", "", "", &errw)

	if errw.Len() != 0 {
		t.Fatalf("publish reported an error: %s", errw.String())
	}
	select {
	case <-events:
	case <-time.After(time.Second):
		t.Fatal("no watch event reached the hub")
	}
}
