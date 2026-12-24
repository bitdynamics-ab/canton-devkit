package lifecycle

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "devkit-handlers-tests-*")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "TestMain: mkdir tempdir:", err)
		os.Exit(2)
	}
	if err := os.Setenv("CANTON_DEVKIT_REGISTRY", root); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "TestMain: setenv:", err)
		os.Exit(2)
	}

	runPreflightForVersion = func(_ context.Context, _ splice.Version, _ types.LocalNetConfigMemory) types.PreflightReport {
		return types.PreflightReport{SchemaVersion: types.SchemaVersion, OK: true}
	}

	runUp = func(context.Context, progress.Progress, *UpOptions) int {
		return exitcode.ExitSuccess
	}

	removeLoaders = func(context.Context, string) ([]string, error) { return nil, nil }

	code := m.Run()
	_ = os.RemoveAll(root)
	os.Exit(code)
}
