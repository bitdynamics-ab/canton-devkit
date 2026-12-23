package config

import (
	"context"
	"net/http"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

type Deps struct {
	VerifyConfig func(ctx context.Context, name string, req check.Request) (types.CheckReport, error)

	ApplyConfig func(ctx context.Context, prog progress.Progress, name string, opts localnetconfig.ApplyOptions) int
	RefuseApply func(name string, opts localnetconfig.ApplyOptions) error
	StartJob    func(w http.ResponseWriter, hub *stream.Hub, name string, op types.Operation, label string, timeout time.Duration, run func(context.Context, progress.Progress) int)
	JobActive   func(name string) bool
}
