package participants

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func builtinState() *registry.State {
	s := registry.NewState("demo", "0.10.4")
	s.Ports["participant_ledger_app-provider"] = 3901
	s.Ports["participant_admin_app-provider"] = 3902
	s.Credentials["app-provider"] = registry.Credential{Role: "app-provider", User: "u", Audience: "a", JWT: "jwt-ap"}
	s.Topology = registry.BuiltinTopology("0.10.4", nil, nil, nil)
	return s
}

func generatedState() *registry.State {
	s := registry.NewState("gen", "0.10.4")
	s.Topology = &registry.Topology{
		DefaultParticipant: "beta",
		Participants: []registry.Participant{
			{Name: "alpha", Ports: map[string]int{registry.PortLedger: 5101}, Auth: registry.ParticipantAuth{User: "alpha-user", Audience: "aud"}},
			{Name: "beta", Ports: map[string]int{registry.PortLedger: 5201}, Auth: registry.ParticipantAuth{JWT: "jwt-beta"}},
		},
	}
	return s
}

func TestList_BuiltinsFollowTheLegacyMaps(t *testing.T) {
	s := builtinState()
	ps := List(s)
	if got := []string{ps[0].Name, ps[1].Name, ps[2].Name}; !reflect.DeepEqual(got, []string{"app-provider", "app-user", "sv"}) {
		t.Fatalf("order = %v", got)
	}
	if ps[0].Ports[registry.PortLedger] != 3901 || ps[0].Ports[registry.PortAdmin] != 3902 {
		t.Errorf("app-provider ports = %v", ps[0].Ports)
	}
	if ps[0].Auth.JWT != "jwt-ap" {
		t.Errorf("app-provider auth = %+v", ps[0].Auth)
	}
	if len(s.Topology.Participants[0].Ports) != 0 {
		t.Errorf("List mutated the stored topology: %v", s.Topology.Participants[0].Ports)
	}
}

func TestList_NilTopologyFallsBackToTheBuiltins(t *testing.T) {
	s := builtinState()
	s.Topology = nil
	if got := Names(s); !reflect.DeepEqual(got, []string{"app-provider", "app-user", "sv"}) {
		t.Errorf("Names = %v", got)
	}
	p, err := Resolve(s, "app-provider")
	if err != nil || p.Ports[registry.PortAdmin] != 3902 {
		t.Errorf("Resolve = %+v, %v", p, err)
	}
}

func TestList_GeneratedParticipantsKeepTheirRecords(t *testing.T) {
	s := generatedState()
	if got := Names(s); !reflect.DeepEqual(got, []string{"alpha", "beta"}) {
		t.Errorf("Names = %v", got)
	}
	p, err := Resolve(s, "alpha")
	if err != nil || p.Ports[registry.PortLedger] != 5101 {
		t.Errorf("Resolve(alpha) = %+v, %v", p, err)
	}
}

func TestDefault(t *testing.T) {
	if got := Default(builtinState()); got != "app-provider" {
		t.Errorf("builtin default = %q", got)
	}
	if got := Default(generatedState()); got != "beta" {
		t.Errorf("generated default = %q", got)
	}
	s := builtinState()
	s.Topology = nil
	if got := Default(s); got != registry.DefaultParticipant {
		t.Errorf("nil topology default = %q", got)
	}
}

func TestResolve_EmptyNameIsTheDefault(t *testing.T) {
	p, err := Resolve(generatedState(), "")
	if err != nil || p.Name != "beta" {
		t.Errorf("Resolve(\"\") = %+v, %v", p, err)
	}
}

func TestResolve_UnknownListsTheInstanceParticipants(t *testing.T) {
	_, err := Resolve(generatedState(), "gamma")
	var unknown *UnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v, want *UnknownError", err)
	}
	want := `unknown participant "gamma" on instance "gen" (participants: alpha, beta)`
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if Validate(generatedState(), "gamma") == nil {
		t.Error("Validate(gamma) = nil")
	}
	if err := Validate(generatedState(), "alpha"); err != nil {
		t.Errorf("Validate(alpha) = %v", err)
	}
}

func TestToken_PrefersTheCapturedJWT(t *testing.T) {
	s := generatedState()
	p, _ := Resolve(s, "beta")
	got, err := Token(s, p)
	if err != nil || got != "jwt-beta" {
		t.Errorf("Token = %q, %v", got, err)
	}
}

func TestToken_SignsFromTheAuthRecord(t *testing.T) {
	s := generatedState()
	p, _ := Resolve(s, "alpha")
	got, err := Token(s, p)
	if err != nil || strings.Count(got, ".") != 2 {
		t.Fatalf("Token = %q, %v", got, err)
	}
	in, err := CredentialInputs(s, p)
	if err != nil || in.Participant != "alpha" || in.User != "alpha-user" || in.Audience != "aud" {
		t.Errorf("CredentialInputs = %+v, %v", in, err)
	}
}

func TestToken_GeneratedWithoutAuthFails(t *testing.T) {
	s := generatedState()
	s.Topology.Participants[0].Auth = registry.ParticipantAuth{}
	p, _ := Resolve(s, "alpha")
	if _, err := Token(s, p); err == nil || !strings.Contains(err.Error(), `"alpha"`) {
		t.Errorf("Token err = %v, want one naming alpha", err)
	}
}

func TestToken_BuiltinSignsFromTheEnvFile(t *testing.T) {
	s := builtinState()
	s.ProjectDir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(s.ProjectDir, "env"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "AUTH_APP_USER_VALIDATOR_USER_NAME=ledger-api-user\nAUTH_APP_USER_AUDIENCE=https://canton.network.global\n"
	if err := os.WriteFile(filepath.Join(s.ProjectDir, "env", "app-user-auth-on.env"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, _ := Resolve(s, "app-user")
	in, err := CredentialInputs(s, p)
	if err != nil || in.User != "ledger-api-user" || in.Audience != "https://canton.network.global" {
		t.Fatalf("CredentialInputs = %+v, %v", in, err)
	}
	if tok, err := Token(s, p); err != nil || tok == "" {
		t.Errorf("Token = %q, %v", tok, err)
	}
	sv, _ := Resolve(s, "sv")
	if _, err := Token(s, sv); err == nil {
		t.Error("Token(sv) without an env file: want error")
	}
}

func TestCredentials_ListsParticipantsWithACapturedJWTInTopologyOrder(t *testing.T) {
	got := Credentials(generatedState())
	want := []registry.Credential{{Role: "beta", JWT: "jwt-beta"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Credentials = %+v, want %+v", got, want)
	}
}
