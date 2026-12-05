package v10

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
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

func TestEphemeralPortsStayValidBehindHostBindIP(t *testing.T) {
	p := splice.InstanceParams{
		Name:       "alice",
		Version:    splice.Version{Tag: "0.10.4", Major: "0.10"},
		ProjectDir: "/tmp/cache/splice-0.10.4",
		Ephemeral:  true,
	}
	env := New().OverlayEnv(p)
	if got := env["TEST_PORT"]; got != "0:" {
		t.Fatalf("Ephemeral TEST_PORT = %q, want %q", got, "0:")
	}
	if got := "127.0.0.1:" + env["TEST_PORT"] + "4901"; got != "127.0.0.1:0:4901" {
		t.Errorf("0.10 mapping ${HOST_BIND_IP}:${TEST_PORT-4901:}4901 renders %q", got)
	}

	p.Ephemeral = false
	if v, ok := New().OverlayEnv(p)["TEST_PORT"]; ok {
		t.Errorf("non-ephemeral OverlayEnv set TEST_PORT=%q", v)
	}
}

func TestHostBindIPReachesTheComposeEnv(t *testing.T) {
	p := splice.InstanceParams{Name: "alice", Version: splice.Version{Tag: "0.10.4", Major: "0.10"}, HostBindIP: "127.0.0.1"}
	if got := New().OverlayEnv(p)["HOST_BIND_IP"]; got != "127.0.0.1" {
		t.Errorf("HOST_BIND_IP = %q, want 127.0.0.1", got)
	}
	p.HostBindIP = ""
	if v, ok := New().OverlayEnv(p)["HOST_BIND_IP"]; ok {
		t.Errorf("HOST_BIND_IP = %q without a bind IP, want it unset", v)
	}
}
