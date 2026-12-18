package ledger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedLedgerInstance(t *testing.T, name string, ports map[string]int, creds map[string]registry.Credential) *registry.State {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.ProjectDir = t.TempDir()
	s.Ports = ports
	if creds != nil {
		s.Credentials = creds
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
	return s
}

func writeAuthEnv(t *testing.T, projectDir string) {
	t.Helper()
	envDir := filepath.Join(projectDir, "env")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"sv-auth-on.env":           "AUTH_SV_AUDIENCE=https://example.com\nAUTH_SV_VALIDATOR_USER_NAME=sv-user",
		"app-provider-auth-on.env": "AUTH_APP_PROVIDER_AUDIENCE=https://example.com\nAUTH_APP_PROVIDER_VALIDATOR_USER_NAME=app-provider-user",
		"app-user-auth-on.env":     "AUTH_APP_USER_AUDIENCE=https://example.com\nAUTH_APP_USER_VALIDATOR_USER_NAME=app-user-user",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(envDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolveLedgerEndpoint_CapturedCreds(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedLedgerInstance(t, "dev",
		map[string]int{
			"participant_ledger_app-user":     2901,
			"participant_ledger_app-provider": 3901,
		},
		map[string]registry.Credential{
			"app-user":     {Role: "app-user", JWT: "captured-app-user-jwt"},
			"app-provider": {Role: "app-provider", JWT: "captured-app-provider-jwt"},
		})

	got, err := resolveLedgerEndpoint("dev", "")
	if err != nil {
		t.Fatalf("resolveLedgerEndpoint: %v", err)
	}
	if got.Endpoint != "localhost:3901" {
		t.Errorf("endpoint = %q, want localhost:3901", got.Endpoint)
	}
	if got.Token != "captured-app-provider-jwt" {
		t.Errorf("token = %q, want captured-app-provider-jwt", got.Token)
	}
	if got.Role != "app-provider" {
		t.Errorf("role = %q, want app-provider (shared default)", got.Role)
	}

	got, err = resolveLedgerEndpoint("dev", "app-user")
	if err != nil {
		t.Fatalf("resolveLedgerEndpoint(app-user): %v", err)
	}
	if got.Endpoint != "localhost:2901" || got.Token != "captured-app-user-jwt" {
		t.Errorf("app-user resolved to %q / %q", got.Endpoint, got.Token)
	}
}

func TestResolveLedgerEndpoint_SignTokenFallback(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := seedLedgerInstance(t, "dev",
		map[string]int{"participant_ledger_app-user": 2901},
		nil)
	writeAuthEnv(t, s.ProjectDir)

	got, err := resolveLedgerEndpoint("dev", "app-user")
	if err != nil {
		t.Fatalf("resolveLedgerEndpoint: %v", err)
	}
	if got.Endpoint != "localhost:2901" {
		t.Errorf("endpoint = %q, want localhost:2901", got.Endpoint)
	}

	if !strings.HasPrefix(got.Token, "eyJ") {
		t.Errorf("token = %q, want a signed JWT (eyJ...)", got.Token)
	}
}

func TestResolveLedgerEndpoint_DefaultInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedLedgerInstance(t, "solo",
		map[string]int{"participant_ledger_app-provider": 2901},
		map[string]registry.Credential{"app-provider": {Role: "app-provider", JWT: "jwt"}})

	got, err := resolveLedgerEndpoint("", "")
	if err != nil {
		t.Fatalf("resolveLedgerEndpoint(default): %v", err)
	}
	if got.Instance != "solo" {
		t.Errorf("instance = %q, want solo (the only registered)", got.Instance)
	}
	if got.Role != "app-provider" {
		t.Errorf("role = %q, want app-provider (shared default)", got.Role)
	}
}

func TestResolveLedgerEndpoint_DefaultInstanceAmbiguous(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedLedgerInstance(t, "one",
		map[string]int{"participant_ledger_app-user": 2901},
		map[string]registry.Credential{"app-user": {JWT: "a"}})
	seedLedgerInstance(t, "two",
		map[string]int{"participant_ledger_app-user": 2902},
		map[string]registry.Credential{"app-user": {JWT: "b"}})

	_, err := resolveLedgerEndpoint("", "")
	if err == nil {
		t.Fatal("expected an error when multiple instances are registered and --name is omitted")
	}
	if !strings.Contains(err.Error(), "multiple instances") {
		t.Errorf("error = %v, want a 'multiple instances' hint", err)
	}
}

func TestResolveLedgerEndpoint_NoInstances(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	_, err := resolveLedgerEndpoint("", "")
	if err == nil {
		t.Fatal("expected an error when no instances are registered")
	}
	if !strings.Contains(err.Error(), "no LocalNet instances") {
		t.Errorf("error = %v, want a 'no instances' hint", err)
	}
}

func TestResolveLedgerEndpoint_MissingPort(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedLedgerInstance(t, "dev",
		map[string]int{"app_user_ui": 4485},
		map[string]registry.Credential{"app-user": {JWT: "jwt"}})

	_, err := resolveLedgerEndpoint("dev", "app-user")
	if err == nil {
		t.Fatal("expected an error when the participant ledger port is not recorded")
	}
	if !strings.Contains(err.Error(), "no recorded participant ledger port") {
		t.Errorf("error = %v, want a port-not-recorded hint", err)
	}
}

func TestResolveLedgerEndpoint_UnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	_, err := resolveLedgerEndpoint("ghost", "app-user")
	if err == nil {
		t.Fatal("expected an error for an unregistered instance")
	}
	if !strings.Contains(err.Error(), "not registered") {
		t.Errorf("error = %v, want 'not registered'", err)
	}
}

func TestResolveLedgerEndpoint_UnknownParticipantListsTheInstanceParticipants(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedLedgerInstance(t, "dev", map[string]int{"participant_ledger_app-user": 2901}, nil)

	_, err := resolveLedgerEndpoint("dev", "observer")
	want := `unknown participant "observer" on instance "dev" (participants: app-provider, app-user, sv)`
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestResolveLedgerEndpoint_GeneratedParticipantAndTopologyDefault(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("gen", "0.10.4")
	s.ProjectDir = t.TempDir()
	s.Topology = &registry.Topology{
		DefaultParticipant: "beta",
		Participants: []registry.Participant{
			{Name: "alpha", Ports: map[string]int{registry.PortLedger: 5101}, Auth: registry.ParticipantAuth{JWT: "jwt-alpha"}},
			{Name: "beta", Ports: map[string]int{registry.PortLedger: 5201}, Auth: registry.ParticipantAuth{User: "beta-user", Audience: "aud"}},
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}

	got, err := resolveLedgerEndpoint("gen", "alpha")
	if err != nil || got.Endpoint != "localhost:5101" || got.Token != "jwt-alpha" || got.Role != "alpha" {
		t.Errorf("alpha = %+v, %v", got, err)
	}
	def, err := resolveLedgerEndpoint("gen", "")
	if err != nil || def.Endpoint != "localhost:5201" || def.Role != "beta" || def.Token == "" {
		t.Errorf("default = %+v, %v", def, err)
	}
}
