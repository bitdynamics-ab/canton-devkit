package lifecycle

import (
	"bytes"
	"context"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestDown_ForceFlagExposed(t *testing.T) {
	if DownCommand().Flags().Lookup("force") == nil {
		t.Fatal("`localnet down` is missing the --force flag")
	}
}

func TestDown_ForceReachesStopper(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "demo", registry.StatusRunning)

	called := false
	installFakeStopper(t, func(context.Context, *registry.State) error {
		called = true
		return nil
	})

	var out, errBuf bytes.Buffer
	code := runDownCommand(context.Background(), &out, &errBuf, downCommandOptions{Name: "demo", Force: true})
	if code != exitcode.ExitSuccess {
		t.Fatalf("code = %d, want ExitSuccess; stderr=%q", code, errBuf.String())
	}
	if !called {
		t.Error("forced down did not reach the stopper")
	}
}
