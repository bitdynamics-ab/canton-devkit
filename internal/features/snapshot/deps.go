package snapshot

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

type Deps struct {
	RestoreState func(name string, restore func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error
	JobActive    func(name string) bool
}
