package snapshot

import (
	"bytes"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func eachStopSignal(t *testing.T, run func(t *testing.T, send func())) {
	t.Helper()
	if runtime.GOOS == "windows" || signal.Ignored(syscall.SIGHUP) {
		t.Skip("the test sends itself SIGHUP")
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			run(t, func() {
				if err := self.Signal(sig); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

func TestSnapshot_InterruptedResumesTheNodesAndLeavesNoFile(t *testing.T) {
	eachStopSignal(t, func(t *testing.T, send func()) {
		isolate(t)
		seedInstance(t, "demo", "0.10.6", registry.StatusRunning)
		fake := &fakeArchiver{Interrupt: send}
		installFake(t, fake)
		dir := t.TempDir()
		var out, errBuf bytes.Buffer
		code := runSnapshot(t.Context(), &out, &errBuf, "demo", filepath.Join(dir, "demo.tgz"))
		if code != exitcode.ExitTimeout || !strings.HasPrefix(errBuf.String(), "the snapshot was interrupted: ") {
			t.Errorf("code = %d, stderr = %q", code, errBuf.String())
		}
		if !fake.Resumed {
			t.Error("the nodes stay paused")
		}
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("left %v, %v", left, err)
		}
	})
}

func TestSnapshot_InterruptedAfterTheDumpWritesNoArchive(t *testing.T) {
	eachStopSignal(t, func(t *testing.T, send func()) {
		isolate(t)
		seedInstance(t, "demo", "0.10.6", registry.StatusRunning)
		installFake(t, &fakeArchiver{InterruptCount: send})
		dir := t.TempDir()
		var out, errBuf bytes.Buffer
		if code := runSnapshot(t.Context(), &out, &errBuf, "demo", filepath.Join(dir, "demo.tgz")); code != exitcode.ExitTimeout {
			t.Errorf("code = %d, stderr = %q", code, errBuf.String())
		}
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("left %v, %v", left, err)
		}
	})
}

func TestRestore_InterruptedInTheLoadStaysPending(t *testing.T) {
	src := archiveOf(t, "0.10.6", nil)
	eachStopSignal(t, func(t *testing.T, send func()) {
		isolate(t)
		seedInstance(t, "demo", "0.10.6", registry.StatusStopped)
		installFake(t, &fakeArchiver{Interrupt: send})
		code, stderr := restoreInto(t, "demo", src, false)
		if code != exitcode.ExitTimeout || !strings.HasPrefix(stderr, "the restore was interrupted: ") || !strings.HasSuffix(stderr, ". "+deletedAndPending) {
			t.Errorf("code = %d, stderr = %q", code, stderr)
		}
		if !readState(t, "demo").RestorePending {
			t.Error("the record does not say that the load did not finish")
		}
	})
}
