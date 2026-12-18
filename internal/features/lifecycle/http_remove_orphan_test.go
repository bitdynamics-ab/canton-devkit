package lifecycle

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TestScrub_OrphanIndexEntry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", root)

	seedInstance(t, "ghost", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusStopped)
	dir := filepath.Join(root, "ghost")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("remove dir: %v", err)
	}
	if _, err := registry.Read("ghost"); err == nil {
		t.Fatalf("test setup: ghost should be unreadable after wipe")
	}
	idx, err := registry.ReadIndex()
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	found := false
	for _, e := range idx.Entries {
		if e.Name == "ghost" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("test setup: ghost should still be in index")
	}

	hub := stream.New()
	defer hub.Close()
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)
	req := httptest.NewRequest(http.MethodDelete, "/api/instances/ghost", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}

	idx, err = registry.ReadIndex()
	if err != nil {
		t.Fatalf("post-scrub read index: %v", err)
	}
	for _, e := range idx.Entries {
		if e.Name == "ghost" {
			t.Errorf("orphan entry %q still in index after DELETE", e.Name)
		}
	}
}

func TestScrub_TrulyUnknownStill404(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	hub := stream.New()
	defer hub.Close()
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)

	req := httptest.NewRequest(http.MethodDelete, "/api/instances/never-existed", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}
