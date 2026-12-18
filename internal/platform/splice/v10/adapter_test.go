package v10

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestMajorVersion(t *testing.T) {
	if got := New().MajorVersion(); got != "0.10" {
		t.Fatalf("MajorVersion() = %q, want 0.10", got)
	}
}

func TestDelegatesComposeSurface(t *testing.T) {
	a := New()
	if len(a.ComposeFiles()) == 0 || len(a.EnvFiles()) == 0 || len(a.Profiles()) == 0 {
		t.Fatal("0.10 adapter must expose the same compose surface as 0.6")
	}
	if !a.SupportsAlphaProtocol() {
		t.Fatal("0.10 must keep alpha-protocol support from 0.6")
	}
}

func TestOverlayEnvEphemeralUsesExplicitZeroHostPort(t *testing.T) {
	a := New()
	env := a.OverlayEnv(splice.InstanceParams{
		Name:       "dev",
		Version:    splice.Version{Tag: "0.10.0", Major: "0.10"},
		ProjectDir: "/tmp/cache/splice-0.10.0",
		Ephemeral:  true,
	})
	if got := env["TEST_PORT"]; got != "0:" {
		t.Fatalf("TEST_PORT = %q, want %q", got, "0:")
	}

	nonEphemeral := a.OverlayEnv(splice.InstanceParams{
		Name:       "dev",
		Version:    splice.Version{Tag: "0.10.0", Major: "0.10"},
		ProjectDir: "/tmp/cache/splice-0.10.0",
		Ephemeral:  false,
	})
	if _, ok := nonEphemeral["TEST_PORT"]; ok {
		t.Fatalf("non-ephemeral OverlayEnv unexpectedly set TEST_PORT=%q", nonEphemeral["TEST_PORT"])
	}
}
