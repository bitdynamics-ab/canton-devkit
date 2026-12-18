package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestRunDown_PersistsStoppingBeforeCompose(t *testing.T) {
	name := "stopping-state"
	seedRunningInstance(t, name)

	var observed registry.Status
	opts := &DownOptions{
		Name: name,
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerFn(func(context.Context) error {
				s, err := registry.Read(name)
				if err != nil {
					t.Fatalf("registry.Read during compose: %v", err)
				}
				observed = s.Status
				return nil
			})
		},
	}

	var out, errBuf bytes.Buffer
	if code := RunDown(context.Background(), &out, &errBuf, opts); code != exitcode.ExitSuccess {
		t.Fatalf("RunDown = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if observed != registry.StatusStopping {
		t.Errorf("observed Status at compose-down time = %q, want %q (transitional state not persisted before compose)",
			observed, registry.StatusStopping)
	}
}

func TestRunDown_PreservesStateOnComposeFailure(t *testing.T) {
	name := "compose-fails"
	seedRunningInstance(t, name)

	opts := &DownOptions{
		Name: name,
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerFn(func(context.Context) error {
				return errors.New("docker daemon unreachable")
			})
		},
	}

	var out, errBuf bytes.Buffer
	code := RunDown(context.Background(), &out, &errBuf, opts)
	if code != exitcode.ExitRuntimeFailure {
		t.Fatalf("RunDown = %d, want ExitRuntimeFailure; stderr=%q", code, errBuf.String())
	}

	s, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read after compose failure: %v (state was deleted — regression)", err)
	}
	if s.Status != registry.StatusFailed {
		t.Errorf("Status after compose failure = %q, want %q", s.Status, registry.StatusFailed)
	}
	if _, err := os.Stat(s.DataDir); err != nil {
		t.Errorf("DataDir missing after compose failure: %v (data must be preserved for retry)", err)
	}
	if !strings.Contains(errBuf.String(), "Re-run") {
		t.Errorf("stderr should hint at retry, got %q", errBuf.String())
	}
}

func TestRunDown_InterruptionExitsTimeout(t *testing.T) {
	name := "down-interrupted"
	seedRunningInstance(t, name)

	ctx, cancel := context.WithCancel(context.Background())
	opts := &DownOptions{
		Name: name,
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerFn(func(c context.Context) error {
				cancel()
				return c.Err()
			})
		},
	}

	var out, errBuf bytes.Buffer
	code := RunDown(ctx, &out, &errBuf, opts)
	if code != exitcode.ExitTimeout {
		t.Fatalf("RunDown = %d, want ExitTimeout; stderr=%q", code, errBuf.String())
	}
	s, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read after interruption: %v", err)
	}
	if s.Status != registry.StatusPartial {
		t.Errorf("Status after interruption = %q, want %q", s.Status, registry.StatusPartial)
	}
}

func TestRunDown_HappyPathPreservesRegistry(t *testing.T) {
	name := "down-happy"
	seedRunningInstance(t, name)

	opts := &DownOptions{
		Name: name,
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerFn(func(context.Context) error { return nil })
		},
	}

	var out, errBuf bytes.Buffer
	if code := RunDown(context.Background(), &out, &errBuf, opts); code != exitcode.ExitSuccess {
		t.Fatalf("RunDown = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	s, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry entry should be preserved after down, got err=%v", err)
	}
	if s.Status != registry.StatusStopped {
		t.Errorf("Status = %q, want %q", s.Status, registry.StatusStopped)
	}
}

func TestRunDown_NeverRemovesVolumes(t *testing.T) {
	name := "down-keeps-volumes"
	seedRunningInstance(t, name)

	var capturedRemoveVolumes bool
	var called bool
	opts := &DownOptions{
		Name: name,
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return removeVolumesCapture(func(_ context.Context, removeVolumes bool) error {
				called = true
				capturedRemoveVolumes = removeVolumes
				return nil
			})
		},
	}

	var out, errBuf bytes.Buffer
	if code := RunDown(context.Background(), &out, &errBuf, opts); code != exitcode.ExitSuccess {
		t.Fatalf("RunDown = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if !called {
		t.Fatal("compose Stop was never invoked")
	}
	if capturedRemoveVolumes {
		t.Error("RunDown passed removeVolumes=true — `down` must preserve ledger volumes (data-loss regression)")
	}
}

type removeVolumesCapture func(context.Context, bool) error

func (f removeVolumesCapture) Stop(ctx context.Context, removeVolumes bool) error {
	return f(ctx, removeVolumes)
}

func seedRunningInstance(t *testing.T, name string) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	dataDir := registry.DataDirFor(name)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "sentinel"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	state := registry.NewState(name, "0.6.4")
	state.ComposeProject = "canton-" + name
	state.ComposeFiles = []string{"/nonexistent/compose.yaml"}
	state.DataDir = dataDir
	state.ProjectDir = t.TempDir()
	state.Status = registry.StatusRunning
	if err := registry.Write(state); err != nil {
		t.Fatalf("seed registry.Write: %v", err)
	}
}

type downerFn func(context.Context) error

func (f downerFn) Stop(ctx context.Context, _ bool) error { return f(ctx) }
