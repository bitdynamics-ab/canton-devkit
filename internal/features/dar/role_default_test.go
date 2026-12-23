package dar

import (
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func TestDARConnectParticipant_LeavesTheDefaultToTheInstance(t *testing.T) {
	var f connectFlags
	cmd := &cobra.Command{Use: "test"}
	f.register(cmd)
	got := cmd.Flags().Lookup("participant").DefValue
	if got != "" {
		t.Errorf("--participant default = %q, want none", got)
	}
}

func TestDARConnectResolve_UsesTheInstanceParticipants(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("gen", "0.10.4")
	s.Topology = &registry.Topology{
		DefaultParticipant: "alpha",
		Participants: []registry.Participant{{
			Name:          "alpha",
			InternalPorts: map[string]int{registry.PortAdmin: 5102},
			Ports:         map[string]int{registry.PortAdmin: 61102},
			Auth:          registry.ParticipantAuth{JWT: "jwt-alpha"},
		}},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}

	cfg, err := (&connectFlags{Instance: "gen", Role: "alpha"}).resolve()
	if err != nil || cfg.Host != "localhost:61102" || cfg.Token != "jwt-alpha" {
		t.Errorf("resolve(alpha) = %+v, %v", cfg, err)
	}

	unset := &connectFlags{Instance: "gen"}
	if cfg, err := unset.resolve(); err != nil || cfg.Host != "localhost:61102" {
		t.Errorf("resolve() without a participant = %+v, %v", cfg, err)
	}

	_, err = (&connectFlags{Instance: "gen", Role: "app-provider"}).resolve()
	want := `unknown participant "app-provider" on instance "gen" (participants: alpha)`
	if err == nil || err.Error() != want {
		t.Errorf("resolve(app-provider) err = %v, want %q", err, want)
	}
}

func TestTargetRoles_AllParticipantsFollowTheInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(registry.NewState("demo", "0.10.4")); err != nil {
		t.Fatal(err)
	}
	got, err := targetRoles(&connectFlags{Instance: "demo"}, true)
	if err != nil || strings.Join(got, ",") != "app-provider,app-user,sv" {
		t.Errorf("targetRoles = %v, %v", got, err)
	}
	if _, err := targetRoles(&connectFlags{Instance: "ghost"}, true); err == nil {
		t.Error("targetRoles for an unregistered instance: want error")
	}
}

func TestAllParticipantsHelpNamesNoFixedParticipant(t *testing.T) {
	usage := buildUpload().Flags().Lookup("all-participants").Usage
	for _, name := range registry.BuiltinParticipantNames() {
		if strings.Contains(usage, name) {
			t.Errorf("--all-participants help names %s, which an instance may not have: %q", name, usage)
		}
	}
}
