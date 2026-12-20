package snapshot

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"

type Deps struct {
	RestoreState func(name string, restore func() (*registry.State, error)) error
	JobActive    func(name string) bool
}
