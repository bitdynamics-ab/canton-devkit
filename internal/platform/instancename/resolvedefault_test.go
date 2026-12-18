package instancename

import (
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestResolveDefault(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if got, err := ResolveDefault("named"); err != nil || got != "named" {
		t.Errorf("ResolveDefault(named) = %q, %v", got, err)
	}
	if _, err := ResolveDefault(""); err == nil || !strings.Contains(err.Error(), "no LocalNet instances registered") {
		t.Errorf("empty registry: err = %v", err)
	}
	if err := registry.Write(registry.NewState("one", "0.10.4")); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveDefault(""); err != nil || got != "one" {
		t.Errorf("one instance: ResolveDefault = %q, %v", got, err)
	}
	if err := registry.Write(registry.NewState("two", "0.10.4")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveDefault(""); err == nil || !strings.Contains(err.Error(), "pass --name") {
		t.Errorf("two instances: err = %v", err)
	}
}
