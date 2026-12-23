package env

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedEnvState(t *testing.T, name string) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = "/test/" + name
	s.Status = registry.StatusRunning
	s.Ports = map[string]int{
		"app_user_ui":                     4485,
		"sv_ui":                           4480,
		"postgres":                        5432,
		"participant_ledger_app-user":     2901,
		"participant_admin_app-user":      2902,
		"participant_json_app-user":       2975,
		"participant_ledger_app-provider": 3901,
	}
	s.Credentials = map[string]registry.Credential{
		"app-user": {
			Role:     "app-user",
			User:     "app-user-ledger-api-user",
			Audience: "https://canton.network.global",
			JWT:      "eyJ.autoken.sig",
		},
	}
	s.Parties = map[string]registry.PartyRef{
		"app-user": {
			Alias:   "app-user",
			PartyID: "app-user::1220deadbeef",
			Role:    "app-user",
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func TestBuildEnvExport_IncludesParticipantPorts(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	want := map[string]string{
		"CANTON_INSTANCE":                             "demo",
		"CANTON_SPLICE_VERSION":                       "0.6.4",
		"CANTON_AUTH_FILE":                            filepath.Join("/test/demo", "auth.json"),
		"CANTON_APP_USER_UI_PORT":                     "4485",
		"CANTON_SV_UI_PORT":                           "4480",
		"CANTON_POSTGRES_PORT":                        "5432",
		"CANTON_PARTICIPANT_LEDGER_APP_USER_PORT":     "2901",
		"CANTON_PARTICIPANT_ADMIN_APP_USER_PORT":      "2902",
		"CANTON_PARTICIPANT_JSON_APP_USER_PORT":       "2975",
		"CANTON_PARTICIPANT_LEDGER_APP_PROVIDER_PORT": "3901",
	}
	for k, v := range want {
		if ex.Vars[k] != v {
			t.Errorf("Vars[%q] = %q, want %q", k, ex.Vars[k], v)
		}
	}
}

func TestBuildEnvExport_AuthFileWrittenAndExported(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	dataDir := t.TempDir()
	s := registry.NewState("demo", "0.6.4")
	s.Status = registry.StatusRunning
	s.DataDir = dataDir
	s.Credentials = map[string]registry.Credential{
		"app-provider": {Role: "app-provider", User: "ap-user", Audience: "aud", JWT: "eyJ.real.sig"},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	authPath := filepath.Join(dataDir, "auth.json")
	if ex.Vars["CANTON_AUTH_FILE"] != authPath {
		t.Fatalf("CANTON_AUTH_FILE = %q, want %q", ex.Vars["CANTON_AUTH_FILE"], authPath)
	}
	info, err := os.Stat(authPath)
	if err != nil {
		t.Fatalf("auth.json must exist (CANTON_AUTH_FILE pointed at a missing file): %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("auth.json perms = %o, want 600 (carries dev JWTs)", perm)
	}
	body, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	var got map[string]authFileEntry
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("auth.json is not valid JSON: %v\n%s", err, body)
	}
	if got["app-provider"].JWT != "eyJ.real.sig" {
		t.Errorf("auth.json app-provider jwt = %q, want the real token", got["app-provider"].JWT)
	}
}

func TestBuildEnvExport_AuthFileNotWrittenWhenDirMissing(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	s := registry.NewState("ghost", "0.6.4")
	s.Status = registry.StatusRunning
	s.DataDir = missing
	s.Credentials = map[string]registry.Credential{
		"app-user": {Role: "app-user", JWT: "x"},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}
	ex, err := buildEnvExport("ghost")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if ex.Vars["CANTON_AUTH_FILE"] != filepath.Join(missing, "auth.json") {
		t.Errorf("CANTON_AUTH_FILE = %q, want the conventional path", ex.Vars["CANTON_AUTH_FILE"])
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("builder must not create the missing data dir; stat err = %v", err)
	}
}

func TestBuildEnvExport_AuthFileRewriteTightensPerms(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	dataDir := t.TempDir()
	s := registry.NewState("demo", "0.6.4")
	s.Status = registry.StatusRunning
	s.DataDir = dataDir
	s.Credentials = map[string]registry.Credential{
		"app-provider": {Role: "app-provider", User: "ap-user", Audience: "aud", JWT: "eyJ.real.sig"},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	authPath := filepath.Join(dataDir, "auth.json")
	if err := os.WriteFile(authPath, []byte("{\"stale\":true}\n"), 0o644); err != nil {
		t.Fatalf("pre-seed auth.json: %v", err)
	}

	if _, err := buildEnvExport("demo"); err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}

	info, err := os.Stat(authPath)
	if err != nil {
		t.Fatalf("stat auth.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("auth.json perms = %o, want 600 after rewrite (carries dev JWTs)", perm)
	}
	body, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	var got map[string]authFileEntry
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("auth.json is not valid JSON after rewrite: %v\n%s", err, body)
	}
	if got["app-provider"].JWT != "eyJ.real.sig" {
		t.Errorf("auth.json was not rewritten: app-provider jwt = %q, want the real token", got["app-provider"].JWT)
	}
}

func TestBuildEnvExport_ScanUIURL(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if got := ex.Vars["CANTON_SCAN_UI_URL"]; got != "http://scan.demo.localhost:4480" {
		t.Errorf("CANTON_SCAN_UI_URL = %q, want http://scan.demo.localhost:4480", got)
	}
}

func TestBuildEnvExport_LedgerAPIURLs(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	want := map[string]string{
		"CANTON_APP_USER_JSON_LEDGER_API_URL": "http://json-ledger-api.app-user.demo.localhost:4485",
		"CANTON_APP_USER_GRPC_LEDGER_API_URL": "grpc-ledger-api.app-user.demo.localhost:4485",
		"CANTON_SV_JSON_LEDGER_API_URL":       "http://json-ledger-api.sv.demo.localhost:4480",
		"CANTON_SV_GRPC_LEDGER_API_URL":       "grpc-ledger-api.sv.demo.localhost:4480",
	}
	for k, v := range want {
		if got := ex.Vars[k]; got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	for _, k := range []string{
		"CANTON_APP_PROVIDER_JSON_LEDGER_API_URL",
		"CANTON_APP_PROVIDER_GRPC_LEDGER_API_URL",
		"CANTON_JSON_LEDGER_API_URL",
		"CANTON_GRPC_LEDGER_API_URL",
	} {
		if got, ok := ex.Vars[k]; ok {
			t.Errorf("%s should be absent (no app_provider_ui port), got %q", k, got)
		}
	}
}

func TestBuildEnvExport_URLsUseInstanceScopedHosts(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("demo", "0.6.4")
	s.DataDir = "/test/demo"
	s.Status = registry.StatusRunning
	s.Ports = map[string]int{
		"app_user_ui":                     4485,
		"app_provider_ui":                 4486,
		"sv_ui":                           4480,
		"participant_json_app-user":       2975,
		"participant_json_app-provider":   3975,
		"participant_json_sv":             4975,
		"participant_ledger_app-user":     2901,
		"participant_ledger_app-provider": 3901,
		"participant_ledger_sv":           4901,
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	checked := 0
	for k, v := range ex.Vars {
		if !strings.HasSuffix(k, "_URL") {
			continue
		}
		checked++
		host, _, err := net.SplitHostPort(strings.TrimPrefix(v, "http://"))
		if err != nil {
			t.Errorf("%s = %q: %v", k, v, err)
			continue
		}
		if !strings.HasSuffix(host, ".demo.localhost") {
			t.Errorf("%s = %q, want a <service>[.<role>].demo.localhost host; if the gateway has no route, add one under assets/nginx", k, v)
		}
	}
	if checked == 0 {
		t.Fatal("no _URL variables exported")
	}
}

func TestBuildEnvExport_SVLedgerAPIURLsAbsentWithoutGatewayPort(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("demo", "0.6.4")
	s.DataDir = "/test/demo"
	s.Status = registry.StatusRunning
	s.Ports = map[string]int{"participant_json_sv": 4975, "participant_ledger_sv": 4901}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	for _, k := range []string{"CANTON_SV_JSON_LEDGER_API_URL", "CANTON_SV_GRPC_LEDGER_API_URL"} {
		if got, ok := ex.Vars[k]; ok {
			t.Errorf("%s should be absent (no SV gateway port), got %q", k, got)
		}
	}
}

func TestBuildEnvExport_LedgerAPIAliases(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("demo", "0.6.4")
	s.ProjectDir = t.TempDir()
	s.DataDir = "/test/demo"
	s.Status = registry.StatusRunning
	s.Ports = map[string]int{"app_provider_ui": 4486}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	want := map[string]string{
		"CANTON_APP_PROVIDER_JSON_LEDGER_API_URL": "http://json-ledger-api.app-provider.demo.localhost:4486",
		"CANTON_APP_PROVIDER_GRPC_LEDGER_API_URL": "grpc-ledger-api.app-provider.demo.localhost:4486",
		"CANTON_JSON_LEDGER_API_URL":              "http://json-ledger-api.app-provider.demo.localhost:4486",
		"CANTON_GRPC_LEDGER_API_URL":              "grpc-ledger-api.app-provider.demo.localhost:4486",
	}
	for k, v := range want {
		if got := ex.Vars[k]; got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestBuildEnvExport_ParticipantListAndDefault(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	if got := ex.Vars["CANTON_PARTICIPANTS"]; got != "app-provider,app-user,sv" {
		t.Errorf("CANTON_PARTICIPANTS = %q", got)
	}
	if got := ex.Vars["CANTON_DEFAULT_PARTICIPANT"]; got != "app-provider" {
		t.Errorf("CANTON_DEFAULT_PARTICIPANT = %q", got)
	}
}

func TestBuildEnvExport_FollowsTheTopologyParticipants(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("gen", "0.10.4")
	s.ProjectDir = t.TempDir()
	s.DataDir = "/test/gen"
	s.Status = registry.StatusRunning
	s.Ports = map[string]int{"alpha_ui": 4600, "beta_ui": 4700}
	s.Topology = &registry.Topology{
		DefaultParticipant: "beta",
		Participants: []registry.Participant{
			{Name: "alpha", UIPortKey: "alpha_ui", Auth: registry.ParticipantAuth{User: "alpha-user", Audience: "aud", JWT: "eyJ.alpha.sig"}},
			{Name: "beta", UIPortKey: "beta_ui"},
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("gen")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	want := map[string]string{
		"CANTON_PARTICIPANTS":              "alpha,beta",
		"CANTON_DEFAULT_PARTICIPANT":       "beta",
		"CANTON_ALPHA_JSON_LEDGER_API_URL": "http://json-ledger-api.alpha.gen.localhost:4600",
		"CANTON_BETA_GRPC_LEDGER_API_URL":  "grpc-ledger-api.beta.gen.localhost:4700",
		"CANTON_JSON_LEDGER_API_URL":       "http://json-ledger-api.beta.gen.localhost:4700",
		"CANTON_GRPC_LEDGER_API_URL":       "grpc-ledger-api.beta.gen.localhost:4700",
		"CANTON_ALPHA_JWT":                 "eyJ.alpha.sig",
		"CANTON_ALPHA_USER":                "alpha-user",
		"CANTON_ALPHA_AUDIENCE":            "aud",
	}
	for k, v := range want {
		if got := ex.Vars[k]; got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if _, ok := ex.Vars["CANTON_BETA_JWT"]; ok {
		t.Error("CANTON_BETA_JWT should be absent: beta has no captured JWT")
	}
}

func TestBuildEnvExport_UsesThePortsOfAParticipantWithoutAGateway(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("bank", "0.10.4")
	s.ProjectDir = t.TempDir()
	s.DataDir = "/test/bank"
	s.Status = registry.StatusRunning
	s.Topology = &registry.Topology{
		DefaultParticipant: "bank-a",
		Participants: []registry.Participant{
			{Name: "bank-a", Ports: map[string]int{registry.PortLedger: 5201, registry.PortJSON: 5275}},
			{Name: "bank-b"},
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("bank")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	for k, want := range map[string]string{
		"CANTON_BANK_A_JSON_LEDGER_API_URL": "http://localhost:5275",
		"CANTON_BANK_A_GRPC_LEDGER_API_URL": "localhost:5201",
		"CANTON_JSON_LEDGER_API_URL":        "http://localhost:5275",
		"CANTON_GRPC_LEDGER_API_URL":        "localhost:5201",
	} {
		if got := ex.Vars[k]; got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	for _, k := range []string{"CANTON_BANK_B_JSON_LEDGER_API_URL", "CANTON_BANK_B_GRPC_LEDGER_API_URL"} {
		if got, ok := ex.Vars[k]; ok {
			t.Errorf("%s = %q for a participant without recorded ports", k, got)
		}
	}
}

func TestBuildEnvExport_NoScanUIWhenPortMissing(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("noscan", "0.6.4")
	s.ProjectDir = t.TempDir()
	s.DataDir = "/test/noscan"
	s.Status = registry.StatusRunning
	s.Ports = map[string]int{"app_user_ui": 4485}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("noscan")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if _, ok := ex.Vars["CANTON_SCAN_UI_URL"]; ok {
		t.Errorf("CANTON_SCAN_UI_URL present without sv_ui port: %q", ex.Vars["CANTON_SCAN_UI_URL"])
	}
}

func TestBuildEnvExport_PartyIDsDistinctFromUser(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if got := ex.Vars["CANTON_APP_USER_PARTY"]; got != "app-user::1220deadbeef" {
		t.Errorf("CANTON_APP_USER_PARTY = %q, want the real party id", got)
	}
	if got := ex.Vars["CANTON_APP_USER_USER"]; got != "app-user-ledger-api-user" {
		t.Errorf("CANTON_APP_USER_USER = %q, want the credential user name", got)
	}
	if ex.Vars["CANTON_APP_USER_PARTY"] == ex.Vars["CANTON_APP_USER_USER"] {
		t.Error("party id conflated with user name — #17 regression")
	}
}

func TestBuildEnvExport_PartySkippedWhenEmpty(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("blank", "0.6.4")
	s.ProjectDir = t.TempDir()
	s.DataDir = "/test/blank"
	s.Status = registry.StatusRunning
	s.Parties = map[string]registry.PartyRef{
		"sv": {Alias: "sv", PartyID: "", Role: "sv"},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ex, err := buildEnvExport("blank")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if _, ok := ex.Vars["CANTON_SV_PARTY"]; ok {
		t.Errorf("emitted CANTON_SV_PARTY for an empty PartyID")
	}
}

func TestBuildEnvExport_JWTAlwaysRaw(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if ex.Vars["CANTON_APP_USER_JWT"] != "eyJ.autoken.sig" {
		t.Errorf("JWT = %q, want the captured token", ex.Vars["CANTON_APP_USER_JWT"])
	}
}

func TestBuildEnvExport_NotFound(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if _, err := buildEnvExport("ghost"); err == nil {
		t.Fatal("expected error for unknown instance")
	}
}

func TestBuildEnvExport_SchemaVersion(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if ex.SchemaVersion != apitypes.SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", ex.SchemaVersion, apitypes.SchemaVersion)
	}
	if ex.Instance != "demo" {
		t.Errorf("Instance = %q, want demo", ex.Instance)
	}
}

func TestPortEnvKeyAndCredPrefix(t *testing.T) {
	portCases := map[string]string{
		"app_user_ui":                 "CANTON_APP_USER_UI_PORT",
		"app-provider-ui":             "CANTON_APP_PROVIDER_UI_PORT",
		"participant_ledger_app-user": "CANTON_PARTICIPANT_LEDGER_APP_USER_PORT",
		"SV":                          "CANTON_SV_PORT",
	}
	for in, want := range portCases {
		if got := portEnvKey(in); got != want {
			t.Errorf("portEnvKey(%q) = %q, want %q", in, got, want)
		}
	}
	credCases := map[string]string{
		"sv":           "CANTON_SV",
		"app-user":     "CANTON_APP_USER",
		"app-provider": "CANTON_APP_PROVIDER",
	}
	for in, want := range credCases {
		if got := credEnvKeyPrefix(in); got != want {
			t.Errorf("credEnvKeyPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}
