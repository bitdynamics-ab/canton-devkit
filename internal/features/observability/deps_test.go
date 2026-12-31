package observability

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
)

func stubDeps(t *testing.T) Deps {
	t.Helper()
	return Deps{
		LiveState:              func(_ context.Context, name string) (*registry.State, error) { return registry.Read(name) },
		ReadObservabilityState: func(*registry.State) sidecars.State { return sidecars.State{} },
		SetObservability: func(context.Context, string, bool, bool, io.Writer, func(*registry.State) error) (sidecars.Result, error) {
			t.Fatal("unexpected SetObservability call")
			return sidecars.Result{}, nil
		},
		InstanceObservabilityEnabled: func(string) bool { return false },
		SharedPrometheusEndpoint: func(context.Context) (string, int, error) {
			return "", 0, errors.New("shared observability stack is not running")
		},
		SharedGrafanaURL: func(context.Context, string) string { return "" },
	}
}
