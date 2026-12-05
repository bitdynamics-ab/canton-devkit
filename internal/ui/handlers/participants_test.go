package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
)

func participantsSrv(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	MountParticipants(mux)
	MountAuth(mux)
	MountContracts(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestParticipantsList_ReportsTheTopology(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := participantsSrv(t)

	resp, err := http.Get(srv.URL + "/api/instances/demo/participants")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got apitypes.ParticipantsResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != apitypes.SchemaVersion || got.Instance != "demo" || got.DefaultParticipant != "app-provider" {
		t.Errorf("envelope = %+v", got)
	}
	var names []string
	for _, p := range got.Participants {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "app-provider,app-user,sv" {
		t.Fatalf("participants = %v, want topology order", names)
	}
	provider, user, sv := got.Participants[0], got.Participants[1], got.Participants[2]
	if !provider.Default || user.Default || sv.Default {
		t.Errorf("default flags = %v %v %v", provider.Default, user.Default, sv.Default)
	}
	if provider.Ports["ledger"] != 3901 || provider.Ports["admin"] != 3902 || provider.Ports["json"] != 3975 {
		t.Errorf("app-provider ports = %v", provider.Ports)
	}
	if len(user.Ports) != 0 {
		t.Errorf("app-user ports = %v, want none recorded", user.Ports)
	}
	if provider.UIPortKey != "app_provider_ui" || provider.UIPort != 4445 || !provider.HasWalletUI || !provider.HasANS {
		t.Errorf("app-provider UI = %+v", provider)
	}
	if sv.Kind != "sv" || sv.UIPort != 4480 || !sv.HasWalletUI || sv.HasANS {
		t.Errorf("sv = %+v", sv)
	}
	if !provider.Builtin || !sv.Builtin {
		t.Errorf("built-in participants not flagged")
	}
}

func TestParticipantsList_Errors(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := participantsSrv(t)
	for path, want := range map[string]int{
		"/api/instances/ghost/participants":    http.StatusNotFound,
		"/api/instances/Bad_Name/participants": http.StatusBadRequest,
	} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s status = %d, want %d", path, resp.StatusCode, want)
		}
	}
}

func TestJWT_ParticipantField(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := participantsSrv(t)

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

func TestContractsList_ParticipantQuery(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedWithCredentials(t, "demo", "app-provider::1220a8d2")
	srv := participantsSrv(t)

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

func darUploadFields(t *testing.T, fields map[string][]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for key, values := range fields {
		for _, v := range values {
			if err := mw.WriteField(key, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	fw, err := mw.CreateFormFile("file", "app.dar")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("dar-bytes"))
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func TestDARUpload_ParticipantFields(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	stub := &darPackageStub{darIDs: []string{"uploaded-id-1"}}
	port := startDARStub(t, stub)
	seedDARInstance(t, "demo", map[string]int{"app-user": port})
	srv, _ := darMux(t)

	cases := []struct {
		name   string
		fields map[string][]string
		code   int
		body   string
	}{
		{"participants", map[string][]string{"participants": {"app-user"}}, http.StatusOK, `"participant": "app-user"`},
		{"participant", map[string][]string{"participant": {"app-user"}}, http.StatusOK, `"participant": "app-user"`},
		{"agreeing lists", map[string][]string{"participants": {"app-user"}, "roles": {"app-user"}}, http.StatusOK, `"role": "app-user"`},
		{"disagreeing lists", map[string][]string{"participants": {"app-user"}, "roles": {"sv"}}, http.StatusBadRequest, "participants and roles disagree"},
		{"disagreeing single", map[string][]string{"participant": {"app-user"}, "role": {"sv"}}, http.StatusBadRequest, "participant and role disagree"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, ct := darUploadFields(t, c.fields)
			resp, err := http.Post(srv.URL+"/api/instances/demo/dar", ct, body)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != c.code || !strings.Contains(string(raw), c.body) {
				t.Errorf("status = %d body = %s; want %d containing %q", resp.StatusCode, raw, c.code, c.body)
			}
		})
	}
}
