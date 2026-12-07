package types

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var registryToAPI = map[registry.Status]string{
	registry.StatusCreating: "creating",
	registry.StatusRunning:  "running",
	registry.StatusStopping: "stopping",
	registry.StatusStopped:  "stopped",
	registry.StatusFailed:   "failed",
	registry.StatusPartial:  "partial",
}

func TestStatus_ProjectionLockedToRegistry(t *testing.T) {
	all := []registry.Status{
		registry.StatusCreating,
		registry.StatusRunning,
		registry.StatusStopping,
		registry.StatusStopped,
		registry.StatusFailed,
		registry.StatusPartial,
	}
	for _, s := range all {
		mapped, ok := registryToAPI[s]
		if !ok {
			t.Errorf("registry.Status %q has no entry in registryToAPI", s)
			continue
		}
		if mapped == "" {
			t.Errorf("registry.Status %q maps to empty string", s)
		}
	}

	for k := range registryToAPI {
		found := false
		for _, s := range all {
			if s == k {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("registryToAPI key %q is not in the registry.Status* set — stale entry?", k)
		}
	}
}
