package lifecycle

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func restartMux(t *testing.T) (*httptest.Server, *stream.Hub) {
	t.Helper()
	jobsReset()
	prevWork := recreateWork
	recreateWork = func(context.Context, *stream.Hub, string, string) {}
	t.Cleanup(func() { recreateWork = prevWork })
	hub := stream.New()
	t.Cleanup(func() { hub.Close() })
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, hub
}

func TestRestart_StoppedInstance202(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "pebble", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusStopped)
	srv, _ := restartMux(t)

	versions := make(chan string, 1)
	recreateWork = func(_ context.Context, _ *stream.Hub, _, version string) {
		versions <- version
	}

	resp, err := http.Post(srv.URL+"/api/instances/pebble/recreate",
		"application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	if h := resp.Header.Get("Content-Type"); h != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", h)
	}
	if got := <-versions; got != "0.6.4" {
		t.Errorf("recreate version = %q, want the recorded 0.6.4", got)
	}
	var body types.CreateInstanceAccepted
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Instance != "pebble" {
		t.Errorf("instance = %q, want pebble", body.Instance)
	}
	if body.EventsURL != "/api/instances/pebble/events" {
		t.Errorf("events_url = %q, want /api/instances/pebble/events",
			body.EventsURL)
	}
}

func TestRestart_RunningInstance202(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusRunning)
	srv, _ := restartMux(t)

	done := make(chan struct{})
	recreateWork = func(context.Context, *stream.Hub, string, string) {
		close(done)
	}

	resp, err := http.Post(srv.URL+"/api/instances/demo/recreate",
		"application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	<-done
}

func TestRestart_UnknownInstance404(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := restartMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/ghost/recreate",
		"application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if jobs.Active("ghost") {
		t.Errorf("jobs.Active(ghost) = true after 404; jobs slot leaked")
	}
}

func TestRestart_InvalidName400(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := restartMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/UPPERCASE/recreate",
		"application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestRestart_AlreadyInFlight409(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "busy", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusStopped)
	srv, _ := restartMux(t)

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	recreateWork = func(context.Context, *stream.Hub, string, string) {
		close(started)
		<-release
		close(done)
	}

	resp1, err := http.Post(srv.URL+"/api/instances/busy/recreate",
		"application/json", nil)
	if err != nil {
		t.Fatalf("first POST: %v", err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusAccepted {
		t.Fatalf("first POST status = %d, want 202", resp1.StatusCode)
	}
	<-started

	resp2, err := http.Post(srv.URL+"/api/instances/busy/recreate",
		"application/json", nil)
	if err != nil {
		t.Fatalf("second POST: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("second POST status = %d, want 409", resp2.StatusCode)
	}

	close(release)
	<-done
}

func TestRecreate_BringsUpWithSavedProfiles(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	const name = "recycled"
	want := seedStoppedWithSavedProfiles(t, name)
	results := runRealUpWithFakes(t)
	jobsReset()
	hub := stream.New()
	t.Cleanup(func() { hub.Close() })
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	resp, err := http.Post(srv.URL+"/api/instances/"+name+"/recreate", "application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	assertBroughtUpWithSavedProfiles(t, name, want, results)
}
