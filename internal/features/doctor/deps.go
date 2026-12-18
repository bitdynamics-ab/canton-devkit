package doctor

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
)

type Deps struct {
	UIReachabilityCheck func(ctx context.Context) docker.CheckResult
}
