package instancename

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestValidateName(t *testing.T) {
	valid := []string{"alice", "alice-net", "a", "a-b-c", "test123"}
	for _, n := range valid {
		if err := ValidateName(n); err != nil {
			t.Errorf("expected %q valid, got %v", n, err)
		}
	}

	invalid := []string{
		"",
		"-alice",
		"alice-",
		"has space",
		"has_underscore",
		"Test123",
		"slash/in",
		string(make([]byte, 64)),
	}
	for _, n := range invalid {
		if err := ValidateName(n); err == nil {
			t.Errorf("expected %q invalid", n)
		}
	}
}

func TestValidateName_DelegatesToRegistry(t *testing.T) {
	for _, n := range []string{"MyStack", "my_stack", "..", "a/b"} {
		if registry.ValidateName(n) == nil {
			t.Fatalf("test premise broken: registry.ValidateName accepts %q", n)
		}
		if ValidateName(n) == nil {
			t.Errorf("instancename.ValidateName accepted %q but registry rejects it (policies diverged)", n)
		}
	}
}
