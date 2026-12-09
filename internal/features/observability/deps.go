package observability

import (
	"context"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
)

type Deps struct {
	ReadObservabilityState       func(state *registry.State) sidecars.State
	SetObservability             func(ctx context.Context, state *registry.State, wantProm, wantGraf bool, logw io.Writer) (sidecars.Result, error)
	InstanceObservabilityEnabled func(instance string) bool
	SharedPrometheusEndpoint     func(ctx context.Context) (string, int, error)
	SharedGrafanaURL             func(ctx context.Context, instance string) string
}
