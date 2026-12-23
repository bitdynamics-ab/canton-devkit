package check

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
)

type Deps struct {
	CollectCheck func(ctx context.Context, name string, req check.Request) (types.CheckReport, error)
}
