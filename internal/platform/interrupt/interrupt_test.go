package interrupt_test

import (
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/interrupt"
)

func signalSelf(t *testing.T, sig os.Signal) {
	t.Helper()
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

func TestContext_EndsWithTheProcessBeingStopped(t *testing.T) {
	if runtime.GOOS == "windows" || signal.Ignored(syscall.SIGHUP) {
		t.Skip("the test sends itself SIGHUP")
	}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		ctx, stop := interrupt.Context(t.Context())
		signalSelf(t, sig)
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Errorf("%s did not end the context", sig)
		}
		stop()
	}
}

func TestContext_KeepsAProcessUnderNohupRunning(t *testing.T) {
	if runtime.GOOS == "windows" || signal.Ignored(syscall.SIGHUP) {
		t.Skip("the test sends itself SIGHUP")
	}
	signal.Ignore(syscall.SIGHUP)
	defer signal.Reset(syscall.SIGHUP)
	ctx, stop := interrupt.Context(t.Context())
	defer stop()
	signalSelf(t, syscall.SIGHUP)
	select {
	case <-ctx.Done():
		t.Error("a hangup ended the context although the process ignores it")
	case <-time.After(200 * time.Millisecond):
	}
}
