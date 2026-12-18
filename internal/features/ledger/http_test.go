package ledger

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedInstanceWithPorts(t *testing.T, name, version string, ports map[string]int, status registry.Status) {
	t.Helper()
	s := registry.NewState(name, version)
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Ports = ports
	s.Status = status
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func contractsTxMux(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func readErrBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	_ = resp.Body.Close()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("parse JSON: %v; body=%s", err, body)
	}
	return out
}

func TestMountContracts_InvalidName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/UPPERCASE_NAME/contracts")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountContracts_UnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/nobody/contracts")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestMountContracts_InvalidRole(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-user": 9999},
		registry.StatusRunning)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts?role=intruder")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if !strings.Contains(toStr(body["code"]), "INVALID_REQUEST") {
		t.Errorf("error code = %v, want INVALID_REQUEST", body["code"])
	}
	if !strings.Contains(fmt.Sprint(body["remediation"]), "app-provider, app-user, sv") {
		t.Errorf("remediation = %v, want the instance's participants", body["remediation"])
	}
}

func TestMountContracts_MissingParticipantPort(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 4485},
		registry.StatusRunning)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if got := toStr(body["code"]); got != "PARTICIPANT_PORT_NOT_RECORDED" {
		t.Errorf("error code = %q, want PARTICIPANT_PORT_NOT_RECORDED", got)
	}
}

func TestMountContracts_DefaultRoleIsAppProvider(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)

	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-user": 9999},
		registry.StatusRunning)
	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want 503 (default role looks up app-provider port)", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if got := toStr(body["code"]); got != "PARTICIPANT_PORT_NOT_RECORDED" {
		t.Errorf("error code = %q, want PARTICIPANT_PORT_NOT_RECORDED", got)
	}

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-provider": 9999},
		registry.StatusRunning)
	resp, err = http.Get(srv.URL + "/api/instances/demo/contracts")
	if err != nil {
		t.Fatalf("GET provider-port: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (provider port found, JWT missing)", resp.StatusCode)
	}
	body = readErrBody(t, resp)
	if msg := toStr(body["error"]); !strings.Contains(msg, "app-provider") {
		t.Errorf("missing-cred error should name app-provider, got %q", msg)
	}
}

func TestMountContracts_MissingCredential(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-user": 9999},
		registry.StatusRunning)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
}

func TestMountTransactions_InvalidName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/.../transactions")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountTransactions_UnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/nobody/transactions")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestMountTransactions_InvalidRole(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-user": 9999},
		registry.StatusRunning)
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/transactions?role=intruder")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountTransactions_MissingParticipantPort(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 4485},
		registry.StatusRunning)
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/transactions?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if got := toStr(body["code"]); got != "PARTICIPANT_PORT_NOT_RECORDED" {
		t.Errorf("error code = %q, want PARTICIPANT_PORT_NOT_RECORDED", got)
	}
}

func TestMountContractsStream_InvalidName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/UPPERCASE/contracts/stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountContractsStream_UnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/nobody/contracts/stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestMountContractsStream_InvalidSince(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-user": 9999},
		registry.StatusRunning)
	srv := contractsTxMux(t)
	cases := []struct {
		name, query string
	}{
		{"non-integer", "since=abc"},
		{"negative", "since=-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, err := http.Get(srv.URL + "/api/instances/demo/contracts/stream?role=app-user&" + c.query)
			if err != nil {
				t.Fatalf("GET: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (since must be a non-negative integer)", resp.StatusCode)
			}
		})
	}
}

func TestMountContractsStream_InvalidRole(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-user": 9999},
		registry.StatusRunning)
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts/stream?role=intruder")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountContractsStream_MissingParticipantPort(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 4485},
		registry.StatusRunning)
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts/stream?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if got := toStr(body["code"]); got != "PARTICIPANT_PORT_NOT_RECORDED" {
		t.Errorf("error code = %q, want PARTICIPANT_PORT_NOT_RECORDED", got)
	}
}

func TestMountContractDetail_InvalidName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/UPPER/contracts/abc:1")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountContractDetail_UnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/nobody/contracts/abc:1")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestMountContractDetail_InvalidRole(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"participant_ledger_app-user": 9999},
		registry.StatusRunning)
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts/abc:1?role=intruder")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountContractDetail_MissingParticipantPort(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 4485},
		registry.StatusRunning)
	srv := contractsTxMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/contracts/abc:1?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if got := toStr(body["code"]); got != "PARTICIPANT_PORT_NOT_RECORDED" {
		t.Errorf("error code = %q, want PARTICIPANT_PORT_NOT_RECORDED", got)
	}
}

func TestMountContractDetail_RoutedDistinctFromStream(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4",
		map[string]int{"app_user_ui": 4485},
		registry.StatusRunning)
	srv := contractsTxMux(t)

	for _, path := range []string{
		"/api/instances/demo/contracts/stream?role=app-user",
		"/api/instances/demo/contracts/somecid?role=app-user",
	} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("path=%s status=%d want 503", path, resp.StatusCode)
		}
	}
}

func toStr(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func TestContractsList_ParticipantQuery(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithPorts(t, "demo", "0.6.4", map[string]int{"participant_ledger_app-provider": 3901}, registry.StatusRunning)
	srv := contractsTxMux(t)

	cases := []struct {
		query string
		code  int
		body  string
	}{
		{"?participant=bogus", http.StatusBadRequest, "app-provider, app-user, sv"},
		{"?participant=sv&role=app-user", http.StatusBadRequest, "participant and role disagree"},
		{"?participant=app-user", http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED"},
		{"?participant=app-user&role=app-user", http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED"},
	}
	for _, c := range cases {
		resp, err := http.Get(srv.URL + "/api/instances/demo/contracts" + c.query)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != c.code || !strings.Contains(string(raw), c.body) {
			t.Errorf("%s: status = %d body = %s; want %d containing %q", c.query, resp.StatusCode, raw, c.code, c.body)
		}
	}
}
