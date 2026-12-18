package localnet

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedDownInstance(t *testing.T, name string, status registry.Status) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Status = status
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func installFakeStopper(t *testing.T, fn func(ctx context.Context, st *registry.State) error) {
	t.Helper()
	installStopper(t, fn)
}

func TestDown_NotFoundIsIdempotentSuccess(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	var out, errBuf bytes.Buffer
	code := runDownCommand(context.Background(), &out, &errBuf, downCommandOptions{Name: "ghost"})
	if code != exitcode.ExitSuccess {
		t.Fatalf("code = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Nothing to do") {
		t.Errorf("expected 'Nothing to do' hint, got %q", out.String())
	}
}

func TestDown_AlreadyStoppedIsNoOpSuccess(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "demo", registry.StatusStopped)

	called := false
	installFakeStopper(t, func(context.Context, *registry.State) error {
		called = true
		return errors.New("stopper should not run on already-stopped instance")
	})

	var out, errBuf bytes.Buffer
	code := runDownCommand(context.Background(), &out, &errBuf, downCommandOptions{Name: "demo"})
	if code != exitcode.ExitSuccess {
		t.Fatalf("code = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if called {
		t.Error("stopper was called on already-stopped instance")
	}
	if !strings.Contains(out.String(), "already stopped") {
		t.Errorf("expected 'already stopped' hint, got %q", out.String())
	}
}

func TestDown_HappyPath_StatusStoppingBeforeCompose(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "demo", registry.StatusRunning)

	var observed registry.Status
	installFakeStopper(t, func(context.Context, *registry.State) error {
		if s, err := registry.Read("demo"); err == nil {
			observed = s.Status
		}
		return nil
	})

	var out, errBuf bytes.Buffer
	code := runDownCommand(context.Background(), &out, &errBuf, downCommandOptions{Name: "demo"})
	if code != exitcode.ExitSuccess {
		t.Fatalf("code = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if observed != registry.StatusStopping {
		t.Errorf("status during compose call = %q, want %q (stopping must persist before compose)",
			observed, registry.StatusStopping)
	}
	got, err := registry.Read("demo")
	if err != nil {
		t.Fatalf("registry entry should be preserved after down, got err=%v", err)
	}
	if got.Status != registry.StatusStopped {
		t.Errorf("Status = %q, want %q", got.Status, registry.StatusStopped)
	}
}

func TestDown_ComposeFailureMarksFailedExits4(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "demo", registry.StatusRunning)
	installFakeStopper(t, func(context.Context, *registry.State) error {
		return errors.New("docker daemon vanished")
	})

	var out, errBuf bytes.Buffer
	code := runDownCommand(context.Background(), &out, &errBuf, downCommandOptions{Name: "demo"})
	if code != exitcode.ExitRuntimeFailure {
		t.Fatalf("code = %d, want ExitRuntimeFailure (%d); stderr=%q",
			code, exitcode.ExitRuntimeFailure, errBuf.String())
	}
	got, err := registry.Read("demo")
	if err != nil {
		t.Fatalf("registry entry should be preserved for retry: %v", err)
	}
	if got.Status != registry.StatusFailed {
		t.Errorf("Status = %q, want %q",
			got.Status, registry.StatusFailed)
	}
	if !strings.Contains(errBuf.String(), "preserved") {
		t.Errorf("stderr should mention state preservation, got %q", errBuf.String())
	}
}

func TestDown_InterruptionMarksPartialExits3(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "demo", registry.StatusRunning)

	ctx, cancel := context.WithCancel(context.Background())
	installFakeStopper(t, func(c context.Context, _ *registry.State) error {
		cancel()
		time.Sleep(5 * time.Millisecond)
		return c.Err()
	})

	var out, errBuf bytes.Buffer
	code := runDownCommand(ctx, &out, &errBuf, downCommandOptions{Name: "demo"})
	if code != exitcode.ExitTimeout {
		t.Fatalf("code = %d, want ExitTimeout (%d); stderr=%q",
			code, exitcode.ExitTimeout, errBuf.String())
	}
	got, err := registry.Read("demo")
	if err != nil {
		t.Fatalf("registry entry should be preserved for retry: %v", err)
	}
	if got.Status != registry.StatusPartial {
		t.Errorf("Status = %q, want %q",
			got.Status, registry.StatusPartial)
	}
	if !strings.Contains(errBuf.String(), "Interrupted") {
		t.Errorf("stderr should explain interruption, got %q", errBuf.String())
	}
}

func TestDown_DefaultStopPassesEnvFiles(t *testing.T) {
	dataDir := t.TempDir()
	_, err := localnet.WriteOverlayEnv(dataDir, map[string]string{
		"PARTY_HINT":   "env-test-localparty-1",
		"IMAGE_TAG":    "0.6.4",
		"LOCALNET_DIR": t.TempDir(),
	})
	if err != nil {
		t.Fatalf("WriteOverlayEnv: %v", err)
	}
	st := &registry.State{
		Name:           "env-test",
		SpliceVersion:  "0.6.4",
		ComposeProject: "canton-env-test",
		ProjectDir:     t.TempDir(),
		DataDir:        dataDir,
		ComposeFiles:   []string{"compose.yaml"},
	}
	stopErr := defaultStop(context.Background(), st)
	if stopErr != nil && strings.Contains(stopErr.Error(), "PARTY_HINT") {
		t.Fatalf("defaultStop still fails with PARTY_HINT error: %v", stopErr)
	}
}

func TestDown_InvalidNameRejected(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	cmd := DownCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--name", "bad/name"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for invalid --name")
	}
}

func TestDown_InvalidNameRejectedPositional(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	cmd := DownCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"bad/name"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for invalid positional name")
	}
}

func TestDownHasNoStopAlias(t *testing.T) {
	cmd := DownCommand()
	for _, a := range cmd.Aliases {
		if a == "stop" {
			t.Fatal("`down` must not alias 'stop' — it's a standalone command now")
		}
	}
}

func TestDown_RejectsPositionalAndFlag(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	cmd := DownCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"mynet", "--name", "mynet"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error when both positional and --name are provided")
	}
}

func TestDown_LockAcquiredBeforeStateBranch(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "demo", registry.StatusStopped)

	release, err := registry.Lock("demo")
	if err != nil {
		t.Fatalf("seed lock: %v", err)
	}
	defer release()

	stopperRan := false
	installFakeStopper(t, func(context.Context, *registry.State) error {
		stopperRan = true
		return nil
	})

	var out, errBuf bytes.Buffer
	code := runDownCommand(context.Background(), &out, &errBuf,
		downCommandOptions{Name: "demo"})

	if code == exitcode.ExitSuccess {
		t.Fatalf("RunDown returned ExitSuccess while lock was held — short-circuited on state before Lock (lock-ordering regression). stderr=%q", errBuf.String())
	}
	if code != exitcode.ExitUserError {
		t.Fatalf("RunDown returned %d, want ExitUserError; stderr=%q", code, errBuf.String())
	}
	if stopperRan {
		t.Error("stopper ran despite lock contention — lock not held across the call")
	}
}
