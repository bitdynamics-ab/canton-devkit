package localnet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

// seedEnvState writes a running instance with the full endpoint /
// credential / party set the env builder is supposed to surface.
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

// TestBuildEnvExport_IncludesParticipantPorts pins the core fix: every
// port in state.Ports — including the participant Ledger/Admin/JSON
// API ports — is exported as CANTON_<KEY>_PORT. These are the
// endpoints an external dApp needs, and the divergent UI export used
// to hide them.
func TestBuildEnvExport_IncludesParticipantPorts(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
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

// TestBuildEnvExport_AuthFileWrittenAndExported pins that
// CANTON_AUTH_FILE must point at a file that actually exists. The
// builder writes <DataDir>/auth.json (0600, real per-role creds) and
// emits the var; a script doing `jq < $CANTON_AUTH_FILE` then works.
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

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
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

// TestBuildEnvExport_AuthFileNotWrittenWhenDirMissing pins the edge: a
// stale instance whose data dir is gone still gets the conventional
// CANTON_AUTH_FILE path (it documents where the file lives), but the
// builder must NOT MkdirAll a tree to write into — no file is created.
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
	ex, err := BuildEnvExport("ghost")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	if ex.Vars["CANTON_AUTH_FILE"] != filepath.Join(missing, "auth.json") {
		t.Errorf("CANTON_AUTH_FILE = %q, want the conventional path", ex.Vars["CANTON_AUTH_FILE"])
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("builder must not create the missing data dir; stat err = %v", err)
	}
}

// TestBuildEnvExport_AuthFileRewriteTightensPerms pins that an export
// rewrites auth.json atomically every call and re-tightens a
// pre-existing world-readable file (it carries dev JWTs). After
// rewriting over a pre-seeded 0644 file the perms must be 0600 and the
// body must still be valid JSON.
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

	// Pre-seed a stale, world-readable auth.json the export must replace.
	authPath := filepath.Join(dataDir, "auth.json")
	if err := os.WriteFile(authPath, []byte("{\"stale\":true}\n"), 0o644); err != nil {
		t.Fatalf("pre-seed auth.json: %v", err)
	}

	if _, err := BuildEnvExport("demo"); err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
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

// TestBuildEnvExport_ScanUIURL pins that the scan UI is surfaced under
// an explicit, self-describing key carrying the instance-scoped scan
// vhost hint.
func TestBuildEnvExport_ScanUIURL(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	if got := ex.Vars["CANTON_SCAN_UI_URL"]; got != "http://scan.demo.localhost:4480" {
		t.Errorf("CANTON_SCAN_UI_URL = %q, want http://scan.demo.localhost:4480", got)
	}
}

// TestBuildEnvExport_LedgerAPIURLs pins the per-role JSON/gRPC Ledger
// API URL vars behind the role-scoped ledger vhosts. seedEnvState
// records app_user_ui (4485) and sv_ui (4480) but no app_provider_ui,
// so app-user + sv vars are present and the unqualified aliases are
// absent.
func TestBuildEnvExport_LedgerAPIURLs(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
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
	// No app_provider_ui port → no app-provider vars, no aliases.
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

// TestBuildEnvExport_LedgerAPIAliases pins the unqualified
// CANTON_{JSON,GRPC}_LEDGER_API_URL aliases pointing at the
// app-provider participant when its UI port is recorded.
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

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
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

	ex, err := BuildEnvExport("demo")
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

	ex, err := BuildEnvExport("gen")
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

// TestBuildEnvExport_NoScanUIWhenPortMissing — the scan URL is only
// emitted when sv_ui was actually captured; an instance that came up
// without the SV profile must not get a dangling CANTON_SCAN_UI_URL.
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

	ex, err := BuildEnvExport("noscan")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	if _, ok := ex.Vars["CANTON_SCAN_UI_URL"]; ok {
		t.Errorf("CANTON_SCAN_UI_URL present without sv_ui port: %q", ex.Vars["CANTON_SCAN_UI_URL"])
	}
}

// TestBuildEnvExport_PartyIDsDistinctFromUser pins the party-id fix: party
// ids come from state.Parties (real on-ledger ids), NOT from the
// credential User (a ledger-api user name). Conflating the two is the
// defect the old UI partiesFromCredentials shipped.
func TestBuildEnvExport_PartyIDsDistinctFromUser(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	if got := ex.Vars["CANTON_APP_USER_PARTY"]; got != "app-user::1220deadbeef" {
		t.Errorf("CANTON_APP_USER_PARTY = %q, want the real party id", got)
	}
	// The ledger-api user name still rides on _USER and must NOT be
	// reused as the party.
	if got := ex.Vars["CANTON_APP_USER_USER"]; got != "app-user-ledger-api-user" {
		t.Errorf("CANTON_APP_USER_USER = %q, want the credential user name", got)
	}
	if ex.Vars["CANTON_APP_USER_PARTY"] == ex.Vars["CANTON_APP_USER_USER"] {
		t.Error("party id conflated with user name — #17 regression")
	}
}

// TestBuildEnvExport_PartySkippedWhenEmpty — a PartyRef with no
// PartyID (not yet scanned) must not emit a blank CANTON_<ROLE>_PARTY.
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

	ex, err := BuildEnvExport("blank")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	if _, ok := ex.Vars["CANTON_SV_PARTY"]; ok {
		t.Errorf("emitted CANTON_SV_PARTY for an empty PartyID")
	}
}

// TestBuildEnvExport_JWTAlwaysRaw pins the LocalNet credential export.
func TestBuildEnvExport_JWTAlwaysRaw(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
	}
	if ex.Vars["CANTON_APP_USER_JWT"] != "eyJ.autoken.sig" {
		t.Errorf("JWT = %q, want the captured token", ex.Vars["CANTON_APP_USER_JWT"])
	}
}

// TestBuildEnvExport_NotFound surfaces registry.ErrNotFound so callers
// can map it to a clean 404 / user error.
func TestBuildEnvExport_NotFound(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if _, err := BuildEnvExport("ghost"); err == nil {
		t.Fatal("expected error for unknown instance")
	}
}

// TestBuildEnvExport_SchemaVersion ensures the shared export carries
// the api/types schema version both surfaces validate against.
func TestBuildEnvExport_SchemaVersion(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedEnvState(t, "demo")

	ex, err := BuildEnvExport("demo")
	if err != nil {
		t.Fatalf("BuildEnvExport: %v", err)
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
		if got := PortEnvKey(in); got != want {
			t.Errorf("PortEnvKey(%q) = %q, want %q", in, got, want)
		}
	}
	credCases := map[string]string{
		"sv":           "CANTON_SV",
		"app-user":     "CANTON_APP_USER",
		"app-provider": "CANTON_APP_PROVIDER",
	}
	for in, want := range credCases {
		if got := CredEnvKeyPrefix(in); got != want {
			t.Errorf("CredEnvKeyPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}
