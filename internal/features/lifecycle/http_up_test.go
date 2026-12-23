package lifecycle

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func resumeMux(t *testing.T) (*httptest.Server, *stream.Hub) {
	t.Helper()
	jobsReset()
	hub := stream.New()
	t.Cleanup(func() { hub.Close() })
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, hub
}

func TestResume_StoppedInstance202(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "pebble", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusStopped)

	upOpts := make(chan *UpOptions, 1)
	origUp := runUp
	t.Cleanup(func() { runUp = origUp })
	runUp = func(_ context.Context, _ progress.Progress, opts *UpOptions) int {
		upOpts <- opts
		return exitcode.ExitSuccess
	}

	srv, _ := resumeMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/pebble/up",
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

	select {
	case opts := <-upOpts:
		if opts.Name != "pebble" {
			t.Errorf("bring-up name = %q, want pebble", opts.Name)
		}
		if opts.Version != "0.6.4" {
			t.Errorf("bring-up version = %q, want 0.6.4", opts.Version)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resume never reached bring-up")
	}
}

func TestResume_SkipsProvisioningOnlyWhenAsked(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "pebble", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusStopped)
	skipped := make(chan bool, 1)
	origUp := runUp
	t.Cleanup(func() { runUp = origUp })
	runUp = func(_ context.Context, _ progress.Progress, opts *UpOptions) int {
		skipped <- opts.SkipProvision
		return exitcode.ExitSuccess
	}
	srv, _ := resumeMux(t)
	for body, want := range map[string]int{
		`{"skip_provision":true}`: http.StatusAccepted,
		`{}`:                      http.StatusAccepted,
		`{"skip_provision":1}`:    http.StatusBadRequest,
		`{"nodes_only":true}`:     http.StatusBadRequest,
	} {
		resp, err := http.Post(srv.URL+"/api/instances/pebble/up", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: status = %d, want %d", body, resp.StatusCode, want)
		}
		if want != http.StatusAccepted {
			continue
		}
		if got := <-skipped; got != strings.Contains(body, "true") {
			t.Errorf("%s: SkipProvision = %v", body, got)
		}
		waitJobsDrain(t, 5*time.Second)
	}
}

func TestResume_UnknownInstance404(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := resumeMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/ghost/up",
		"application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestResume_AlreadyRunning409(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusRunning)
	stubResumeContainers(t, []containers.Info{{Service: "canton", State: "running"}}, nil)
	srv, _ := resumeMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/demo/up",
		"application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", resp.StatusCode)
	}
}

func TestResume_InvalidName400(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := resumeMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/UPPERCASE/up",
		"application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func stubResumeContainers(t *testing.T, infos []containers.Info, err error) {
	t.Helper()
	orig := listContainers
	t.Cleanup(func() { listContainers = orig })
	listContainers = func(context.Context, string) ([]containers.Info, error) {
		return infos, err
	}
}

func TestResume_RunningEntryRefusedWhenDockerUnreachable(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusRunning)
	stubResumeContainers(t, nil, errors.New("Cannot connect to the Docker daemon"))
	srv, _ := resumeMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/demo/up", "application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", resp.StatusCode)
	}
}

func TestResume_StaleRunningEntryWithoutContainers202(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "stale", "0.6.4",
		map[string]int{"app_user_ui": 44440}, registry.StatusRunning)
	stubResumeContainers(t, []containers.Info{{Service: "canton", State: "exited"}}, nil)

	upOpts := make(chan *UpOptions, 1)
	origUp := runUp
	t.Cleanup(func() { runUp = origUp })
	runUp = func(_ context.Context, _ progress.Progress, opts *UpOptions) int {
		upOpts <- opts
		return exitcode.ExitSuccess
	}

	srv, _ := resumeMux(t)
	resp, err := http.Post(srv.URL+"/api/instances/stale/up", "application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	select {
	case opts := <-upOpts:
		if opts.Name != "stale" {
			t.Errorf("bring-up name = %q, want stale", opts.Name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stale running entry never reached bring-up")
	}
}
