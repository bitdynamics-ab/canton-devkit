//go:build unix

package darbuild

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	startChild = "sleep 600 3> alive &\necho $! > child"
	patience   = time.Minute
)

func toolWithChild(t *testing.T, body string) (tool, dir string) {
	t.Helper()
	dir = t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "alive"), 0o600); err != nil {
		t.Fatal(err)
	}
	return fakeTool(t, dir, "dpm", body), dir
}

func within(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatalf("still waiting for %s", what)
	}
}

func childPID(t *testing.T, dir string) int {
	t.Helper()
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		raw, _ := os.ReadFile(filepath.Join(dir, "child"))
		if line, complete := strings.CutSuffix(string(raw), "\n"); complete {
			if pid, err := strconv.Atoi(line); err == nil {
				return pid
			}
		}
	}
	t.Fatal("the tool did not name its child")
	return 0
}

func childOf(t *testing.T, dir string) <-chan struct{} {
	t.Helper()
	started, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		alive, err := os.Open(filepath.Join(dir, "alive"))
		close(started)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.Copy(io.Discard, alive)
		_ = alive.Close()
	}()
	within(t, "the build to start its child", started)
	pid := childPID(t, dir)
	t.Cleanup(func() {
		select {
		case <-ended:
		default:
			_ = syscall.Kill(pid, syscall.SIGKILL)
			within(t, "the child to end", ended)
		}
	})
	return ended
}

func TestBuild_CancellingEndsTheChildrenOfTheTool(t *testing.T) {
	tool, dir := toolWithChild(t, startChild+"\nwait")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- Build(ctx, tool, dir, false) }()
	ended := childOf(t, dir)
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Error("a cancelled build succeeded")
		}
	case <-time.After(patience):
		t.Error("a cancelled build waits for its children")
	}
	within(t, "the cancelled build to end its child", ended)
}

func TestBuild_DoesNotWaitForAProcessThatOutlivesTheTool(t *testing.T) {
	prev := outputGrace
	t.Cleanup(func() { outputGrace = prev })
	outputGrace = 50 * time.Millisecond
	tool, dir := toolWithChild(t, startChild)
	result := make(chan error, 1)
	go func() { result <- Build(context.Background(), tool, dir, false) }()
	ended := childOf(t, dir)
	select {
	case err := <-result:
		if err != nil {
			t.Errorf("the tool succeeded, but the build failed: %v", err)
		}
	case <-time.After(patience):
		t.Error("the build waits for a process that outlives its tool")
	}
	select {
	case <-ended:
		t.Error("the build ended a process that the tool left behind")
	default:
	}
}
