package instancename

import (
	"errors"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func ResolveInstance(name string) (*registry.State, error) {
	if err := registry.ValidateName(name); err != nil {
		return nil, fmt.Errorf("invalid instance name: %w", err)
	}
	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			return nil, fmt.Errorf("instance %q is not registered; run `"+invocation.Name()+" localnet list` to see known names", name)
		}
		return nil, fmt.Errorf("read state for %q: %w", name, err)
	}
	return state, nil
}
