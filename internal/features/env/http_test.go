package env

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func authMux(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func seedWithCredentials(t *testing.T, name, party string) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Ports = map[string]int{
		"app_user_ui":                     4441,
		"app_provider_ui":                 4445,
		"sv_ui":                           4480,
		"swagger_ui":                      4487,
		"postgres":                        5432,
		"participant_ledger_app-provider": 3901,
		"participant_admin_app-provider":  3902,
		"participant_json_app-provider":   3975,
	}
	s.Status = registry.StatusRunning
	s.Credentials = map[string]registry.Credential{
		"app-provider": {
			Role:     "app-provider",
			User:     party,
			Audience: "https://canton.network.global",
			JWT:      "eyJ.seed.token",
		},
	}
	s.Parties = map[string]registry.PartyRef{
		"app-provider": {
			Alias:   "app-provider",
			PartyID: "app-provider::1220deadbeef",
			Role:    "app-provider",
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func TestJWT_DefaultRoleIssued(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/demo/jwt",
		"application/json", strings.NewReader(""))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got jwtResponse
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if got.Role != "app-provider" {
		t.Errorf("default Role = %q, want app-provider", got.Role)
	}
	if got.Party != "app-provider::1220a8d2" {
		t.Errorf("Party = %q, want recorded party", got.Party)
	}
	if got.SchemaVersion != apitypes.SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", got.SchemaVersion, apitypes.SchemaVersion)
	}
	if n := strings.Count(got.Token, "."); n != 2 {
		t.Errorf("Token shape unexpected; %d dots: %q", n, got.Token)
	}
	if got.WarningDev == "" {
		t.Error("WarningDev empty — frontend can't surface dev-secret warning")
	}
}

func TestJWT_ExplicitRoleAccepted(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	body := bytes.NewBufferString(`{"role":"sv","audience":"https://custom.aud"}`)
	resp, err := http.Post(srv.URL+"/api/instances/demo/jwt",
		"application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got jwtResponse
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if got.Role != "sv" {
		t.Errorf("Role = %q, want sv", got.Role)
	}
	if got.Audience != "https://custom.aud" {
		t.Errorf("Audience = %q, want https://custom.aud", got.Audience)
	}
}

func TestJWT_UnknownRoleReturns400(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "p")
	srv := authMux(t)

	body := bytes.NewBufferString(`{"role":"admin"}`)
	resp, err := http.Post(srv.URL+"/api/instances/demo/jwt",
		"application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), "app-provider, app-user, sv") {
		t.Errorf("body = %s, want it to list the instance's participants", raw)
	}
}

func TestJWT_MissingInstanceReturns404(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := authMux(t)

	resp, _ := http.Post(srv.URL+"/api/instances/ghost/jwt",
		"application/json", strings.NewReader(""))
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

func TestAppConfig_EnvFormatIsDefault(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/demo/app-config")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("default Content-Type = %q, want text/plain", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{"# demo · splice 0.6.4",
		"CANTON_APP_PROVIDER_UI_PORT=4445",
		"CANTON_PARTICIPANT_LEDGER_APP_PROVIDER_PORT=3901",
		"CANTON_PARTICIPANT_JSON_APP_PROVIDER_PORT=3975",
		"CANTON_APP_PROVIDER_PARTY=app-provider::1220deadbeef",
		"CANTON_SCAN_UI_URL=http://scan.demo.localhost:4480",
		"CANTON_SV_JSON_LEDGER_API_URL=http://json-ledger-api.sv.demo.localhost:4480",
		"CANTON_SV_GRPC_LEDGER_API_URL=grpc-ledger-api.sv.demo.localhost:4480",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("env body missing %q\nbody:\n%s", want, body)
		}
	}
}

func TestAppConfig_EnvBodyIsSorted(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	read := func() string {
		resp, err := http.Get(srv.URL + "/api/instances/demo/app-config")
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if first, second := read(), read(); first != second {
		t.Errorf("env body not stable across requests:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

func TestAppConfig_JSONFormat(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	resp, _ := http.Get(srv.URL + "/api/instances/demo/app-config?format=json")
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var got apitypes.EnvExport
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if got.Instance != "demo" {
		t.Errorf("Instance = %q, want demo", got.Instance)
	}
	if got.SchemaVersion != apitypes.SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", got.SchemaVersion, apitypes.SchemaVersion)
	}
	if got.Vars["CANTON_PARTICIPANT_LEDGER_APP_PROVIDER_PORT"] != "3901" {
		t.Errorf("participant ledger port missing: %+v", got.Vars)
	}
	if got.Vars["CANTON_APP_PROVIDER_PARTY"] != "app-provider::1220deadbeef" {
		t.Errorf("party id mismatch: %q", got.Vars["CANTON_APP_PROVIDER_PARTY"])
	}
	if got.Vars["CANTON_APP_PROVIDER_JWT"] == "" || got.Vars["CANTON_APP_PROVIDER_JWT"] == "<redacted>" {
		t.Errorf("JWT not returned raw: %q", got.Vars["CANTON_APP_PROVIDER_JWT"])
	}
}

func TestAppConfig_ParityWithCLIEnv(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	resp, _ := http.Get(srv.URL + "/api/instances/demo/app-config?format=json")
	defer func() { _ = resp.Body.Close() }()
	var fromUI apitypes.EnvExport
	if err := json.NewDecoder(resp.Body).Decode(&fromUI); err != nil {
		t.Fatalf("decode UI export: %v", err)
	}

	fromShared, err := buildEnvExport("demo")
	if err != nil {
		t.Fatalf("buildEnvExport: %v", err)
	}
	if !reflect.DeepEqual(fromUI, fromShared) {
		t.Errorf("UI app-config diverged from shared env builder:\nUI:     %+v\nshared: %+v", fromUI, fromShared)
	}
}

func TestAppConfig_YAMLFormat(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	resp, _ := http.Get(srv.URL + "/api/instances/demo/app-config?format=yaml")
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/yaml") {
		t.Errorf("Content-Type = %q, want application/yaml", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{
		"instance: demo",
		"schema_version: 2",
		"vars:",
		"  CANTON_APP_PROVIDER_UI_PORT: 4445",
		"  CANTON_PARTICIPANT_LEDGER_APP_PROVIDER_PORT: 3901",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("YAML body missing %q\nbody:\n%s", want, body)
		}
	}
}

func TestAppConfig_UnknownFormatReturns400(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "p")
	srv := authMux(t)

	resp, _ := http.Get(srv.URL + "/api/instances/demo/app-config?format=xml")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for unknown format", resp.StatusCode)
	}
}

func TestJWT_AlwaysRaw(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/demo/jwt",
		"application/json", strings.NewReader(""))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var got jwtResponse
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if strings.Count(got.Token, ".") != 2 {
		t.Errorf("Token = %q, want a raw JWT", got.Token)
	}
}

func TestJWT_BodyCapEnforced(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "p")
	srv := authMux(t)

	padding := strings.Repeat("x", 8*1024)
	body := `{"role":"app-provider","audience":"` + padding + `"}`
	resp, err := http.Post(srv.URL+"/api/instances/demo/jwt",
		"application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		t.Errorf("8 KiB body accepted (status 200) — body cap regressed")
	}
	if resp.StatusCode < 400 || resp.StatusCode >= 500 {
		t.Errorf("body-cap status = %d, want 4xx", resp.StatusCode)
	}
}

func TestJWT_AuditLogEmittedOnIssue(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	var logBuf bytes.Buffer
	prevOut := log.Default().Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	resp, err := http.Post(srv.URL+"/api/instances/demo/jwt",
		"application/json", strings.NewReader(`{"role":"sv"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_ = resp.Body.Close()

	logLine := logBuf.String()
	for _, want := range []string{
		"audit: jwt_issued",
		`instance="demo"`,
		`role="sv"`,
	} {
		if !strings.Contains(logLine, want) {
			t.Errorf("audit log missing %q\nfull:\n%s", want, logLine)
		}
	}
	if strings.Count(logLine, ".") > 4 {
		t.Errorf("audit line has too many dots (looks like a leaked JWT): %s", logLine)
	}
	if strings.Contains(logLine, "eyJ") {
		t.Error("audit log contains a raw JWT (starts with eyJ) — secret leaked into logs")
	}
}

func TestErrorBody_AlignedWithFriendlyTaxonomy(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "p")
	srv := authMux(t)

	resp, err := http.Post(srv.URL+"/api/instances/demo/jwt",
		"application/json", strings.NewReader(`{"role":"nonexistent"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}

	var got httpjson.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Code == "" {
		t.Error("Code empty — frontend can't branch on stable error token")
	}
	if got.Error == "" {
		t.Error("Error empty — toast has nothing to show")
	}
	if got.Detail != "" {
		t.Errorf("4xx Detail = %q, want empty (attacker-controlled echo risk)", got.Detail)
	}
}

func TestJWTResponse_CarriesSchemaVersion(t *testing.T) {
	requireSchemaVersionField(t, reflect.TypeOf(jwtResponse{}), "jwtResponse")
}

func TestAppConfigExport_CarriesSchemaVersion(t *testing.T) {
	requireSchemaVersionField(t, reflect.TypeOf(apitypes.EnvExport{}), "apitypes.EnvExport")
}

func requireSchemaVersionField(t *testing.T, rt reflect.Type, name string) {
	t.Helper()
	f, ok := rt.FieldByName("SchemaVersion")
	if !ok {
		t.Fatalf("%s missing SchemaVersion field — schema-pin reflection test would fail", name)
	}
	if f.Type.Kind() != reflect.Int {
		t.Errorf("%s.SchemaVersion kind = %v, want int", name, f.Type.Kind())
	}
	if tag := f.Tag.Get("json"); tag != "schema_version" {
		t.Errorf(`%s.SchemaVersion json tag = %q, want "schema_version"`, name, tag)
	}
}

func TestAuth_CacheControlNoStore(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::p")
	srv := authMux(t)

	for _, url := range []string{
		srv.URL + "/api/instances/demo/jwt",
		srv.URL + "/api/instances/demo/app-config?format=json",
	} {
		var resp *http.Response
		var err error
		if strings.Contains(url, "/jwt") {
			resp, err = http.Post(url, "application/json", strings.NewReader(""))
		} else {
			resp, err = http.Get(url)
		}
		if err != nil {
			t.Fatalf("%s: %v", url, err)
		}
		got := resp.Header.Get("Cache-Control")
		_ = resp.Body.Close()
		if got != "no-store" {
			t.Errorf("%s Cache-Control = %q, want no-store — credentials cacheable", url, got)
		}
	}
}

func TestJWT_ParticipantField(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := authMux(t)

	post := func(body string) (*http.Response, []byte) {
		t.Helper()
		resp, err := http.Post(srv.URL+"/api/instances/demo/jwt", "application/json", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp, raw
	}

	resp, raw := post(`{"participant":"sv"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, raw)
	}
	var got jwtResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Role != "sv" || got.Participant != "sv" {
		t.Errorf("role/participant = %q/%q, want sv/sv", got.Role, got.Participant)
	}

	resp, raw = post(`{"participant":"sv","role":"app-user"}`)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "participant and role disagree") {
		t.Errorf("conflict: status = %d body = %s", resp.StatusCode, raw)
	}
}
