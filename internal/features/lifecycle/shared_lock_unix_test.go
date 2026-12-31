//go:build unix

package lifecycle

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func holdSharedStack(t *testing.T) {
	t.Helper()
	orig := sharedLockTimeout
	sharedLockTimeout = 10 * time.Millisecond
	release, err := lockSharedStack(context.Background())
	if err != nil {
		t.Fatalf("lockSharedStack: %v", err)
	}
	watchdog := time.AfterFunc(5*time.Second, func() {
		t.Error("the command waits for the shared stack without a limit")
		release()
	})
	t.Cleanup(func() {
		sharedLockTimeout = orig
		if watchdog.Stop() {
			release()
		}
	})
}

func TestLockSharedStack_StopsWaitingWhenContextEnds(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	release, err := lockSharedStack(context.Background())
	if err != nil {
		t.Fatalf("lockSharedStack: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := lockSharedStack(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("lockSharedStack while held = %v, want context.DeadlineExceeded", err)
	}

	release()
	again, err := lockSharedStack(context.Background())
	if err != nil {
		t.Fatalf("lockSharedStack after release: %v", err)
	}
	again()
}

func TestLockSharedStack_StopsWaitingForAnotherCommand(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	holdSharedStack(t)
	if _, err := lockSharedStack(context.Background()); !errors.Is(err, errSharedStackBusy) {
		t.Errorf("lockSharedStack while held = %v, want errSharedStackBusy", err)
	}
}

func TestRegisterInstance_BusySharedStackStillRegisters(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	rec := &recordingSharedRunner{}
	stubSharedRunner(t, rec)
	state := seedMetricsState("a", 1, 2)
	state.Status = registry.StatusRunning
	if err := registry.Write(state); err != nil {
		t.Fatal(err)
	}
	holdSharedStack(t)

	if _, err := RegisterInstanceAndEnsureStack(context.Background(), state, io.Discard); !errors.Is(err, errSharedStackBusy) {
		t.Errorf("RegisterInstanceAndEnsureStack = %v, want errSharedStackBusy", err)
	}
	if !InstanceObservabilityEnabled("a") {
		t.Error("the instance is not registered, so no later up can connect it")
	}
	if rec.upCalled {
		t.Error("the shared stack was started while another command uses it")
	}
}

func TestTeardown_DoesNotWaitForABusySharedStack(t *testing.T) {
	for name, teardown := range sharedTeardowns(context.Background()) {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			rec := &recordingSharedRunner{}
			stubSharedRunner(t, rec)
			registerRunning(t, "a")
			holdSharedStack(t)

			var atTeardown []string
			code := teardown(t, downerFn(func(context.Context) error {
				atTeardown = slices.Clone(rec.networks)
				return nil
			}))
			if code != 0 {
				t.Fatalf("exit %d", code)
			}
			if len(atTeardown) != 0 {
				t.Errorf("networks while a is torn down = %v, want none", atTeardown)
			}
			if InstanceObservabilityEnabled("a") {
				t.Error("the instance is still registered with the shared Prometheus")
			}
			if rec.stopCalled {
				t.Error("the shared stack was stopped while another command uses it")
			}
		})
	}
}
