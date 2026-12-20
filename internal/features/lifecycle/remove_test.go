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

func seedInstanceStatus(t *testing.T, name string, status registry.Status) {
	t.Helper()
	dataDir := registry.DataDirFor(name)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "sentinel"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.ComposeFiles = []string{"/nonexistent/compose.yaml"}
	s.DataDir = dataDir
	s.ProjectDir = t.TempDir()
	s.Status = status
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func nilDowner() func(string, []string, []string, []string, string, io.Writer) composeDowner {
	return func(string, []string, []string, []string, string, io.Writer) composeDowner {
		return downerFn(func(context.Context) error { return nil })
	}
}

func TestRunRemove_StoppedInstanceDeletesRegistry(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "stopped-one", registry.StatusStopped)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:      "stopped-one",
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if _, err := registry.Read("stopped-one"); err != registry.ErrNotFound {
		t.Errorf("registry entry should be gone, got err=%v", err)
	}
}

func TestRunRemove_CorruptEntryRefusalNamesTheFileToMoveAside(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "corrupt", registry.StatusStopped)
	path := registry.PathFor("corrupt")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:      "corrupt",
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitRuntimeFailure {
		t.Fatalf("RunRemove = %d, want ExitRuntimeFailure; stderr=%q", code, errBuf.String())
	}
	if msg := errBuf.String(); !strings.Contains(msg, "at "+path+",") || !strings.Contains(msg, "move it aside") {
		t.Errorf("refusal does not name %s with a move-aside hint: %q", path, msg)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("refused remove must leave %s in place: %v", path, err)
	}
}

func TestRunRemove_RunningRefusedWithoutForce(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "live-one", registry.StatusRunning)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:      "live-one",
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitUserError {
		t.Fatalf("RunRemove = %d, want ExitUserError", code)
	}
	if _, err := registry.Read("live-one"); err != nil {
		t.Errorf("running instance must survive a refused remove, got err=%v", err)
	}
}

func TestRunRemove_RunningConfirmedTearsDownAndDeletes(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "live-yes", registry.StatusRunning)

	asked := ""
	downCalled := false
	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name: "live-yes",
		ConfirmStop: func(name string) (bool, error) {
			asked = name
			return true, nil
		},
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return removeVolumesCapture(func(_ context.Context, removeVolumes bool) error {
				downCalled = true
				if !removeVolumes {
					t.Error("confirmed remove must pass removeVolumes=true")
				}
				return nil
			})
		},
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if asked != "live-yes" {
		t.Errorf("ConfirmStop asked about %q, want %q", asked, "live-yes")
	}
	if !downCalled {
		t.Error("a confirmed remove must tear the running instance down")
	}
	if _, err := registry.Read("live-yes"); err != registry.ErrNotFound {
		t.Errorf("registry entry should be gone after a confirmed remove, got err=%v", err)
	}
}

func TestRunRemove_RunningDeclinedKeepsInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "live-no", registry.StatusRunning)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:        "live-no",
		ConfirmStop: func(string) (bool, error) { return false, nil },
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerFn(func(context.Context) error {
				t.Error("declined remove must not tear anything down")
				return nil
			})
		},
	})
	if code != exitcode.ExitUserError {
		t.Fatalf("RunRemove = %d, want ExitUserError", code)
	}
	if _, err := registry.Read("live-no"); err != nil {
		t.Errorf("declined remove must preserve the instance, got err=%v", err)
	}
}

func TestRunRemove_ConfirmErrorKeepsInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "live-err", registry.StatusRunning)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:        "live-err",
		ConfirmStop: func(string) (bool, error) { return false, errors.New("stdin is not a terminal") },
		NewRunner:   nilDowner(),
	})
	if code != exitcode.ExitUserError {
		t.Fatalf("RunRemove = %d, want ExitUserError", code)
	}
	if !bytes.Contains(errBuf.Bytes(), []byte("stdin is not a terminal")) {
		t.Errorf("confirmation error should be surfaced; got %q", errBuf.String())
	}
	if _, err := registry.Read("live-err"); err != nil {
		t.Errorf("unconfirmed remove must preserve the instance, got err=%v", err)
	}
}

func TestRunRemove_RunningForcedTearsDownAndDeletes(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "live-force", registry.StatusRunning)

	downCalled := false
	removedVolumes := false
	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:  "live-force",
		Force: true,
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return removeVolumesCapture(func(_ context.Context, removeVolumes bool) error {
				downCalled = true
				removedVolumes = removeVolumes
				return nil
			})
		},
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if !downCalled {
		t.Error("--force remove must invoke compose down on a running instance")
	}
	if !removedVolumes {
		t.Error("--force remove must pass removeVolumes=true to reclaim ledger volumes")
	}
	if _, err := registry.Read("live-force"); err != registry.ErrNotFound {
		t.Errorf("registry entry should be gone after forced remove, got err=%v", err)
	}
}

func TestRunRemove_ForceTeardownFailurePreservesState(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "live-fail", registry.StatusRunning)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:  "live-fail",
		Force: true,
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerFn(func(context.Context) error { return context.DeadlineExceeded })
		},
	})
	if code != exitcode.ExitRuntimeFailure {
		t.Fatalf("RunRemove = %d, want ExitRuntimeFailure", code)
	}
	if _, err := registry.Read("live-fail"); err != nil {
		t.Errorf("state must survive a failed --force teardown, got err=%v", err)
	}
}

type downerWithContainers struct{ remaining []string }

func (d downerWithContainers) Stop(context.Context, bool) error { return context.DeadlineExceeded }

func (d downerWithContainers) RemainingContainers(context.Context) ([]string, error) {
	return d.remaining, nil
}

func TestRunRemove_StoppedTeardownFailureWithLingeringContainersPreservesRegistry(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "stuck", registry.StatusStopped)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name: "stuck",
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerWithContainers{remaining: []string{"c1", "c2"}}
		},
	})
	if code != exitcode.ExitRuntimeFailure {
		t.Fatalf("RunRemove = %d, want ExitRuntimeFailure (containers linger); stderr=%q", code, errBuf.String())
	}
	if _, err := registry.Read("stuck"); err != nil {
		t.Errorf("registry must be preserved when containers remain, got err=%v", err)
	}
}

func TestRunRemove_StoppedTeardownErrorButContainersGoneStillDeletes(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "gone", registry.StatusStopped)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name: "gone",
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
			return downerWithContainers{remaining: nil}
		},
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess (containers already gone); stderr=%q", code, errBuf.String())
	}
	if _, err := registry.Read("gone"); err != registry.ErrNotFound {
		t.Errorf("registry should be scrubbed when no containers remain, got err=%v", err)
	}
}

func TestRunRemove_DryRunChangesNothing(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "dry-one", registry.StatusStopped)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:      "dry-one",
		DryRun:    true,
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if _, err := registry.Read("dry-one"); err != nil {
		t.Errorf("dry-run must not delete the instance, got err=%v", err)
	}
	if !bytes.Contains(out.Bytes(), []byte("would remove")) {
		t.Errorf("dry-run output should describe the plan; got %q", out.String())
	}
}

func TestRunRemove_DryRunRunningReportsPromptWithoutAsking(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "dry-live", registry.StatusRunning)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:   "dry-live",
		DryRun: true,
		ConfirmStop: func(string) (bool, error) {
			t.Error("dry-run must not ask for confirmation")
			return false, nil
		},
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if !bytes.Contains(out.Bytes(), []byte("would ask to tear it down first")) {
		t.Errorf("dry-run should say the running instance would be confirmed; got %q", out.String())
	}
	if _, err := registry.Read("dry-live"); err != nil {
		t.Errorf("dry-run must not remove the instance, got err=%v", err)
	}
}

func TestRunRemove_DryRunOrphanDoesNotCreateLockArtifacts(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "dry-ghost", registry.StatusStopped)
	dataDir := registry.DataDirFor("dry-ghost")
	if err := os.RemoveAll(dataDir); err != nil {
		t.Fatalf("wipe dataDir: %v", err)
	}

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:      "dry-ghost",
		DryRun:    true,
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not recreate orphan data dir, stat err=%v", err)
	}
	idx, _ := registry.ReadIndex()
	found := false
	for _, e := range idx.Entries {
		if e.Name == "dry-ghost" {
			found = true
		}
	}
	if !found {
		t.Error("dry-run must not scrub the orphan index entry")
	}
	if !bytes.Contains(out.Bytes(), []byte("would scrub orphan registry entry")) {
		t.Errorf("dry-run output should describe orphan scrub; got %q", out.String())
	}
}

func TestRunRemove_MissingNameDoesNotCreateLockArtifacts(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	dataDir := registry.DataDirFor("never-registered")

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:      "never-registered",
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("missing-name remove must not create data dir, stat err=%v", err)
	}
	if !bytes.Contains(out.Bytes(), []byte("No instance named \"never-registered\" is registered")) {
		t.Errorf("missing-name output should say no instance is registered; got %q", out.String())
	}
}

func TestRunRemove_OrphanIndexEntryScrubbed(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "ghost", registry.StatusStopped)
	if err := os.RemoveAll(registry.DataDirFor("ghost")); err != nil {
		t.Fatalf("wipe dataDir: %v", err)
	}
	if _, err := registry.Read("ghost"); err != registry.ErrNotFound {
		t.Fatalf("setup: ghost should be unreadable, got %v", err)
	}

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		Name:      "ghost",
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRemove = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	idx, _ := registry.ReadIndex()
	for _, e := range idx.Entries {
		if e.Name == "ghost" {
			t.Error("orphan index entry should be scrubbed")
		}
	}
}

func TestRunRemove_AllSweep(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceStatus(t, "a-stopped", registry.StatusStopped)
	seedInstanceStatus(t, "b-failed", registry.StatusFailed)
	seedInstanceStatus(t, "c-running", registry.StatusRunning)

	var out, errBuf bytes.Buffer
	code := RunRemove(context.Background(), &out, &errBuf, &RemoveOptions{
		All:       true,
		NewRunner: nilDowner(),
	})
	if code != exitcode.ExitUserError {
		t.Fatalf("RunRemove --all = %d, want ExitUserError (running refused)", code)
	}
	if _, err := registry.Read("a-stopped"); err != registry.ErrNotFound {
		t.Errorf("a-stopped should be removed, got %v", err)
	}
	if _, err := registry.Read("b-failed"); err != registry.ErrNotFound {
		t.Errorf("b-failed should be removed, got %v", err)
	}
	if _, err := registry.Read("c-running"); err != nil {
		t.Errorf("c-running should be preserved (refused), got %v", err)
	}
}
