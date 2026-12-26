package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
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

	runPreflightForVersion = func(_ context.Context, _ splice.Version) types.PreflightReport {
		return types.PreflightReport{SchemaVersion: types.SchemaVersion, OK: true}
	}

	runUp = func(context.Context, progress.Progress, *UpOptions) int {
		return exitcode.ExitSuccess
	}

	errNoDocker := errors.New("docker is disabled in unit tests")
	statusProberFn = func(context.Context, *registry.State) ([]types.ServiceStatus, []ContainerHealth, error) {
		return nil, nil, errNoDocker
	}
	reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) {
		return nil, errNoDocker
	}

	code := m.Run()
	_ = os.RemoveAll(root)
	os.Exit(code)
}
