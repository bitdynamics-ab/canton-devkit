package v12

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestMajorVersion(t *testing.T) {
	if got := New().MajorVersion(); got != "0.12" {
		t.Fatalf("MajorVersion() = %q, want 0.12", got)
	}
}

func TestDelegatesComposeSurface(t *testing.T) {
	a := New()
	if len(a.ComposeFiles()) == 0 || len(a.EnvFiles()) == 0 || len(a.Profiles()) == 0 {
		t.Fatal("0.12 adapter must expose the same compose surface as 0.10")
	}
	if !a.SupportsAlphaProtocol() {
		t.Fatal("0.12 must keep alpha-protocol support from 0.10")
	}
	env := a.OverlayEnv(splice.InstanceParams{
		Name:       "dev",
		Version:    splice.Version{Tag: "0.12.0", Major: "0.12"},
		ProjectDir: "/tmp/cache/splice-0.12.0",
		Ephemeral:  true,
	})
	if got := env["TEST_PORT"]; got != "0:" {
		t.Fatalf("TEST_PORT = %q, want %q", got, "0:")
	}
}
