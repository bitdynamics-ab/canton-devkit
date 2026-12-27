package snapshot

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type Deps struct {
	LiveState    func(context.Context, string) (*registry.State, error)
	RestoreState func(name string, restore func() (*registry.State, error)) error
	JobActive    func(name string) bool
}
