package instancename

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("--name is required")
	}
	if err := registry.ValidateName(name); err != nil {
		return fmt.Errorf("--name %w", err)
	}
	return nil
}
