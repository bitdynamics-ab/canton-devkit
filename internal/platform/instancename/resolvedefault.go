package instancename

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func ResolveDefault(instance string) (string, error) {
	if instance != "" {
		return instance, nil
	}
	idx, err := registry.ReadIndex()
	if err != nil {
		return "", fmt.Errorf("list instances: %w", err)
	}
	switch len(idx.Entries) {
	case 0:
		return "", fmt.Errorf("no LocalNet instances registered — run `localnet up <name>`")
	case 1:
		return idx.Entries[0].Name, nil
	default:
		names := make([]string, 0, len(idx.Entries))
		for _, e := range idx.Entries {
			names = append(names, e.Name)
		}
		return "", fmt.Errorf("multiple instances registered (%v) — pass --name to choose one", names)
	}
}
