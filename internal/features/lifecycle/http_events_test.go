package lifecycle

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func hubServingMux(t *testing.T) (*httptest.Server, *stream.Hub) {
	t.Helper()
	hub := stream.New()
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(hub.Close)
	return srv, hub
}

func TestInstanceEvents_RejectsCrossOrigin(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := hubServingMux(t)

	req, _ := http.NewRequest("GET", srv.URL+"/api/instances/demo/events", nil)
	req.Header.Set("Origin", "https://evil.example.com")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin EventSource status = %d, want 403 — per-instance SSE Origin gate missing",
			resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("rejected request still sent SSE Content-Type %q — gate ran too late", ct)
	}
}

func TestInstanceEvents_AllowsSameOrigin(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := hubServingMux(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET",
		srv.URL+"/api/instances/demo/events", nil)
	req.Header.Set("Origin", "http://"+req.Host)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("same-origin EventSource status = %d, want 200 — gate too strict", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	cancel()
	time.Sleep(20 * time.Millisecond)
}

func TestInstanceEvents_NoOriginProceeds(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := hubServingMux(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET",
		srv.URL+"/api/instances/demo/events", nil)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusForbidden {
		t.Errorf("no-Origin EventSource was rejected (403) — curl path should proceed")
	}
	cancel()
	time.Sleep(20 * time.Millisecond)
}
