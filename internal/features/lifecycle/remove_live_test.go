package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func stubContainerState(t *testing.T, state string, err error) {
	t.Helper()
	prev := listProjectContainers
	t.Cleanup(func() { listProjectContainers = prev })
	listProjectContainers = func(context.Context, string) ([]containers.Info, error) {
		return []containers.Info{{Service: "canton", State: state}}, err
	}
}

func TestRemoveChecksContainersNotSavedStatus(t *testing.T) {
	for _, tc := range []struct {
		name, container string
		probeErr        error
		force           bool
		saved           registry.Status
		removed         bool
		httpStatus      int
		message         string
	}{
		{name: "running but saved partial", container: "running", saved: registry.StatusPartial, httpStatus: 409, message: "is running"},
		{name: "running but saved stopped", container: "running", saved: registry.StatusStopped, httpStatus: 409, message: "is running"},
		{name: "paused", container: "paused", saved: registry.StatusPaused, httpStatus: 409, message: "is running"},
		{name: "restarting after a failed start", container: "restarting", saved: registry.StatusFailed, httpStatus: 409, message: "is running"},
		{name: "docker cannot be checked", probeErr: errors.New("daemon down"), saved: registry.StatusStopped, httpStatus: 503, message: "whether"},
		{name: "stopped elsewhere but saved running", container: "exited", saved: registry.StatusRunning, removed: true, httpStatus: 204},
		{name: "forced while running", container: "running", force: true, saved: registry.StatusPartial, removed: true, httpStatus: 204},
		{name: "forced without docker", probeErr: errors.New("daemon down"), force: true, saved: registry.StatusStopped, removed: true, httpStatus: 204},
	} {
		run := func(t *testing.T, out, errw io.Writer, dryRun bool) (int, bool) {
			torn := false
			code := RunRemove(context.Background(), out, errw, &RemoveOptions{
				Name: "demo", Force: tc.force, DryRun: dryRun,
				NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
					return downerFn(func(context.Context) error { torn = true; return nil })
				},
			})
			return code, torn
		}
		t.Run("cli/"+tc.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			seedInstanceStatus(t, "demo", tc.saved)
			stubContainerState(t, tc.container, tc.probeErr)
			for _, dryRun := range []bool{true, false} {
				var out, errw bytes.Buffer
				code, torn := run(t, &out, &errw, dryRun)
				if (code == exitcode.ExitSuccess) != tc.removed || torn != (tc.removed && !dryRun) {
					t.Fatalf("dry run %t: exit=%d torn down=%t, want removed=%t\n%s", dryRun, code, torn, tc.removed, errw.String())
				}
				if !strings.Contains(errw.String(), tc.message) {
					t.Errorf("stderr = %q, want %q", errw.String(), tc.message)
				}
			}
			if _, err := registry.Read("demo"); (err == registry.ErrNotFound) != tc.removed {
				t.Errorf("registry read after remove: %v, want removed=%t", err, tc.removed)
			}
		})
		t.Run("http/"+tc.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			seedInstanceStatus(t, "demo", tc.saved)
			stubContainerState(t, tc.container, tc.probeErr)
			called := false
			mux := http.NewServeMux()
			mux.HandleFunc("DELETE /api/instances/{name}", handleRemoveInstanceWithRunner(stream.New(),
				func(context.Context, io.Writer, io.Writer, *RemoveOptions) int {
					called = true
					return exitcode.ExitSuccess
				}))
			url := "/api/instances/demo"
			if tc.force {
				url += "?force=true"
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, url, nil))
			if rec.Code != tc.httpStatus || called != tc.removed || !strings.Contains(rec.Body.String(), tc.message) {
				t.Fatalf("HTTP %d called=%t body=%s, want %d called=%t", rec.Code, called, rec.Body, tc.httpStatus, tc.removed)
			}
		})
	}
}
