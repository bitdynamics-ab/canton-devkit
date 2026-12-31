package lifecycle

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func fakeRuntimeDocker(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	const script = `#!/bin/sh
printf '%s\n' "$*" >> "$CALLS"
case " $* " in
 *" ps "*)
  if [ "$FAIL_PROBE" = yes ]; then echo "no such file or directory" >&2; exit 1; fi
  printf '%s' "$OBSERVATION";;
 *" port "*) exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("CALLS", log)
	t.Setenv("FAIL_PROBE", "no")
	return log
}

func TestLiveStateAfterSnapshotRecovery(t *testing.T) {
	seedRunningInstance(t, "demo")
	s, err := registry.Read("demo")
	if err != nil {
		t.Fatal(err)
	}
	s.Status = registry.StatusPartial
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteOverlayEnv(s.DataDir, nil); err != nil {
		t.Fatal(err)
	}
	fakeRuntimeDocker(t)
	t.Setenv("OBSERVATION", composeRows("running"))
	live, err := LiveState(t.Context(), "demo")
	if err != nil || live.Status != registry.StatusRunning {
		t.Fatalf("expected live running state after recovery, error = %v", err)
	}
	if saved := readState(t, "demo"); saved.Status != registry.StatusPartial {
		t.Fatalf("saved status = %s", saved.Status)
	}
	t.Setenv("FAIL_PROBE", "yes")
	if live, err := LiveState(t.Context(), "demo"); err == nil || live != nil {
		t.Fatal("returned saved state on probe failure")
	}
}

func TestLiveStateReadsPortsFromDockerWithoutTheLock(t *testing.T) {
	seedRunningInstance(t, "demo")
	s, err := registry.Read("demo")
	if err != nil {
		t.Fatal(err)
	}
	s.Ports["participant_ledger_app-provider"] = 1111
	s.Ports["participant_ledger_app-user"] = 2222
	s.Ports["app_user_ui"] = 3333
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteOverlayEnv(s.DataDir, nil); err != nil {
		t.Fatal(err)
	}
	fakeRuntimeDocker(t)
	t.Setenv("OBSERVATION", strings.Replace(composeRows("running"), "[]",
		`[{"TargetPort":3901,"PublishedPort":61999},{"TargetPort":2901,"PublishedPort":0}]`, 1))
	release, err := registry.Lock("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	live, err := LiveState(t.Context(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if got := live.Ports["participant_ledger_app-provider"]; got != 61999 {
		t.Errorf("moved port = %d, want 61999", got)
	}
	if got, ok := live.Ports["participant_ledger_app-user"]; ok {
		t.Errorf("kept port %d that Docker no longer publishes", got)
	}
	if got := live.Ports["app_user_ui"]; got != 3333 {
		t.Errorf("unrelated port = %d, want 3333", got)
	}
}

func TestRuntimeViewThenHTTPAction(t *testing.T) {
	for _, tc := range []struct {
		action, observed, command string
		saved, want               registry.Status
	}{
		{"start", "exited", "start", registry.StatusRunning, registry.StatusStopped},
		{"stop", "running", "stop", registry.StatusStopped, registry.StatusRunning},
		{"resume", "paused", "unpause", registry.StatusRunning, registry.StatusPaused},
		{"pause", "running", "pause", registry.StatusPaused, registry.StatusRunning},
	} {
		t.Run(tc.action, func(t *testing.T) {
			seedRunningInstance(t, "demo")
			s, err := registry.Read("demo")
			if err != nil {
				t.Fatal(err)
			}
			s.Status = tc.saved
			s.Profiles = []string{"sv", "app-provider"}
			if err := registry.Write(s); err != nil {
				t.Fatal(err)
			}
			overlay, err := WriteOverlayEnv(s.DataDir, nil)
			if err != nil {
				t.Fatal(err)
			}
			calls := fakeRuntimeDocker(t)
			t.Setenv("OBSERVATION", composeRows(tc.observed))
			inst, err := CollectStatus(context.Background(), "demo", true)
			if err != nil || inst.LiveProbeFailed || inst.Status != string(tc.want) {
				t.Fatalf("status=%s probe failed=%t err=%v", inst.Status, inst.LiveProbeFailed, err)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("POST /{name}/start", handleStartInstance(nil))
			mux.HandleFunc("POST /{name}/stop", handleStopInstance())
			mux.HandleFunc("POST /{name}/pause", handlePauseInstance(true))
			mux.HandleFunc("POST /{name}/resume", handlePauseInstance(false))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/demo/"+tc.action, nil))
			if response.Code != http.StatusNoContent {
				t.Fatalf("HTTP %d: %s", response.Code, response.Body.String())
			}
			data, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			log := string(data)
			for _, arg := range []string{"compose -p canton-demo -f " + s.ComposeFiles[0], "--env-file " + overlay, "--profile sv --profile app-provider ps --all", " " + tc.command + "\n"} {
				if !strings.Contains(log, arg) {
					t.Errorf("missing %q in %s", arg, log)
				}
			}
			if strings.Count(log, " ps --all ") != 2 {
				t.Errorf("expected independent read and action probes: %s", log)
			}
		})
	}
}

func TestProbeFailureDoesNotRecreateOrReconcile(t *testing.T) {
	seedRunningInstance(t, "demo")
	s, err := registry.Read("demo")
	if err != nil {
		t.Fatal(err)
	}
	s.Status = registry.StatusPaused
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteOverlayEnv(s.DataDir, nil); err != nil {
		t.Fatal(err)
	}
	fakeRuntimeDocker(t)
	t.Setenv("FAIL_PROBE", "yes")
	result := startExisting(context.Background(), io.Discard, io.Discard, &StartOptions{Name: "demo"})
	if result.exit == 0 || result.recreate != nil {
		t.Fatalf("start result: %+v", result)
	}
	for _, bad := range []string{"", "invalid json", "{}", "[{}]"} {
		if bad != "" {
			t.Setenv("FAIL_PROBE", "no")
		}
		t.Setenv("OBSERVATION", bad)
		_, status, changed := ReconcileOne(context.Background(), "demo")
		if changed || status != registry.StatusPaused {
			t.Fatalf("probe %q changed status to %s", bad, status)
		}
	}
}

func TestRuntimeObservationDuringLockedOperation(t *testing.T) {
	seedRunningInstance(t, "demo")
	stubRuntimeRows(t, composeRows("exited"))
	release, err := registry.Lock("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	inst, err := CollectStatus(context.Background(), "demo", true)
	if err != nil || inst.Status != "running" {
		t.Fatalf("status=%s, err=%v", inst.Status, err)
	}
}

func TestListSlowProjectDoesNotBlockNextProbe(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	for _, name := range []string{"a", "b"} {
		seedListInstance(t, name, registry.StatusRunning, nil)
	}
	idx, err := registry.ReadIndex()
	if err != nil {
		t.Fatal(err)
	}
	prev := statusProberFn
	t.Cleanup(func() { statusProberFn = prev })
	next := make(chan struct{})
	statusProberFn = func(ctx context.Context, s *registry.State) (runtimeView, error) {
		if s.Name == "a" {
			select {
			case <-next:
			case <-ctx.Done():
				t.Error("second project did not start concurrently")
			}
			return runtimeView{}, context.DeadlineExceeded
		}
		close(next)
		return parseRuntime(s, composeRows("paused"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, resp, warning := collectListRows(ctx, idx)
	if !strings.Contains(warning, "for: a") || len(resp.Instances) != 2 || resp.Instances[1].Status != "paused" {
		t.Fatalf("list=%+v warning=%q", resp, warning)
	}
}
