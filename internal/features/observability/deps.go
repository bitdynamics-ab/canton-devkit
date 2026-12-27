package observability

import (
	"context"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
)

type Deps struct {
	LiveState                    func(context.Context, string) (*registry.State, error)
	ReadObservabilityState       func(state *registry.State) sidecars.State
	SetObservability             func(ctx context.Context, instance string, wantProm, wantGraf bool, logw io.Writer, ready func(*registry.State) error) (sidecars.Result, error)
	InstanceObservabilityEnabled func(instance string) bool
	SharedPrometheusEndpoint     func(ctx context.Context) (string, int, error)
	SharedGrafanaURL             func(ctx context.Context, instance string) string
}
