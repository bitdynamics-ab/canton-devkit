package lifecycle

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network/networktest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func containersMatchingSavedStatus(_ context.Context, project string) ([]containers.Info, error) {
	s, err := registry.Read(strings.TrimPrefix(project, "canton-"))
	if err != nil {
		return nil, err
	}
	if s.Status == registry.StatusRunning {
		var out []containers.Info
		for _, service := range splice.CoreServices() {
			out = append(out, containers.Info{Service: service, State: "running"})
		}
		return out, nil
	}
	return nil, nil
}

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

	openConfigNetwork = func(s *registry.State) configNetwork { return fakeNetwork(s) }
	configRetry, checkRetry = networktest.Retry, networktest.Retry

	runUp = func(context.Context, progress.Progress, *UpOptions) int {
		return exitcode.ExitSuccess
	}

	listProjectContainers = containersMatchingSavedStatus

	code := m.Run()
	_ = os.RemoveAll(root)
	os.Exit(code)
}

var fakeNetworks sync.Map

func fakeNetwork(s *registry.State) networktest.Network {
	net := networktest.Network{}
	for _, p := range s.Topology.Participants {
		net[p.Name] = networktest.New(p.Name, p.Synchronizers...)
	}
	kept, _ := fakeNetworks.LoadOrStore(s.DataDir, net)
	return kept.(networktest.Network)
}
