package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

func topologySrv(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	MountTopology(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func postTopology(t *testing.T, srv *httptest.Server, body string) (int, []byte) {
	t.Helper()
	return postTopologyTo(t, srv, "validate", body)
}

func postTopologyTo(t *testing.T, srv *httptest.Server, verb, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(srv.URL+"/api/topology/"+verb, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

func validateBody(t *testing.T, req apitypes.TopologyValidateRequest) string {
	t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTopologyValidate_ReturnsTheSharedReport(t *testing.T) {
	srv := topologySrv(t)
	src := "version: 1\nspliceVersion: 0.10.1\nvalidators: [{name: a, partys: []}]\n"
	for _, strict := range []bool{false, true} {
		status, body := postTopology(t, srv, validateBody(t, apitypes.TopologyValidateRequest{YAML: src, Strict: strict}))
		if status != http.StatusOK {
			t.Fatalf("status = %d: %s", status, body)
		}
		var got apitypes.TopologyValidateResponse
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		want := topology.Check([]byte(src), topology.CheckOptions{Strict: strict})
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Errorf("strict=%v: response\n%s\nwant\n%s", strict, gotJSON, wantJSON)
		}
	}
}

func TestTopologyValidate_AppliesSpliceAndBaseDir(t *testing.T) {
	srv := topologySrv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.dar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\npackages: [{dar: app.dar}, {dar: missing.dar}]\n"
	_, body := postTopology(t, srv, validateBody(t, apitypes.TopologyValidateRequest{YAML: src, BaseDir: dir, SpliceVersion: "0.8.3"}))
	var got apitypes.TopologyValidateResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, i := range got.Issues {
		codes = append(codes, i.Path+"="+i.Code)
	}
	if strings.Join(codes, ",") != "spliceVersion=unsupported,packages[1].dar=not_found" || got.Valid {
		t.Errorf("issues = %v valid=%v", codes, got.Valid)
	}
}

func TestTopologyValidate_RejectsBadRequests(t *testing.T) {
	srv := topologySrv(t)
	big := validateBody(t, apitypes.TopologyValidateRequest{YAML: strings.Repeat("#", topologyBodyMax)})
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"not json":         {"{", http.StatusBadRequest, ErrCodeInvalidRequest},
		"unknown field":    {`{"yaml":"version: 1","file":"x"}`, http.StatusBadRequest, ErrCodeInvalidRequest},
		"relative dir":     {`{"yaml":"version: 1","base_dir":"rel"}`, http.StatusBadRequest, ErrCodeInvalidRequest},
		"over the limit":   {big, http.StatusRequestEntityTooLarge, ErrCodeRequestTooLarge},
		"empty yaml is ok": {`{"yaml":""}`, http.StatusOK, ""},
	} {
		status, body := postTopology(t, srv, tc.body)
		if status != tc.status {
			t.Errorf("%s: status = %d, want %d: %s", name, status, tc.status, body)
			continue
		}
		var e errorBody
		_ = json.Unmarshal(body, &e)
		if e.Code != tc.code {
			t.Errorf("%s: code = %q, want %q", name, e.Code, tc.code)
		}
	}
}

func TestTopologyBuiltinsAndSchema(t *testing.T) {
	srv := topologySrv(t)
	resp, err := http.Get(srv.URL + "/api/topology/builtins")
	if err != nil {
		t.Fatal(err)
	}
	var builtins apitypes.TopologyBuiltinsResponse
	err = json.NewDecoder(resp.Body).Decode(&builtins)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("builtins: %d %v", resp.StatusCode, err)
	}
	want := topology.BuiltinsReport()
	if len(builtins.Builtins) != len(want.Builtins) || builtins.Builtins[1] != want.Builtins[1] || builtins.SchemaVersion != apitypes.SchemaVersion {
		t.Errorf("builtins = %+v", builtins)
	}

	resp, err = http.Get(srv.URL + "/api/topology/schema")
	if err != nil {
		t.Fatal(err)
	}
	var schema, wantSchema map[string]any
	err = json.NewDecoder(resp.Body).Decode(&schema)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("schema: %d %v %s", resp.StatusCode, err, resp.Header.Get("Content-Type"))
	}
	_ = json.Unmarshal(topology.JSONSchema(), &wantSchema)
	gotJSON, _ := json.Marshal(schema)
	wantJSON, _ := json.Marshal(wantSchema)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Error("GET /api/topology/schema differs from topology.JSONSchema")
	}
}

func TestTopologyPlan_ReturnsTheSharedPlan(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(registry.NewState("lab", "0.10.2")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.dar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := topologySrv(t)
	src := "version: 1\nspliceVersion: 0.10.2\nvalidators: [{name: app-provider}, {name: app-user}, {name: trader}]\npackages: [{dar: app.dar}]\n"
	body, _ := json.Marshal(apitypes.TopologyPlanRequest{YAML: src, BaseDir: dir, Instance: "lab"})
	status, resp := postTopologyTo(t, srv, "plan", string(body))
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, resp)
	}
	want, _ := json.Marshal(localnet.TopologyPlanReport([]byte(src), "lab", []string{dir}, topology.CurrentProject()))
	var compact bytes.Buffer
	if err := json.Compact(&compact, resp); err != nil || !bytes.Equal(compact.Bytes(), want) {
		t.Errorf("response\n%s\nwant\n%s", resp, want)
	}
	var got apitypes.TopologyPlanResponse
	if err := json.Unmarshal(resp, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Valid || got.Changes == nil || got.Changes.Class != topology.ChangeRestart || !got.Plan.Packages[0].DARs[0].Exists {
		t.Errorf("plan = %+v changes = %+v", got.Plan, got.Changes)
	}
}

func TestTopologyPlan_RejectsBadRequests(t *testing.T) {
	srv := topologySrv(t)
	for name, tc := range map[string]struct {
		body   string
		status int
	}{
		"not json":      {"{", http.StatusBadRequest},
		"unknown field": {`{"yaml":"version: 1","strict":true}`, http.StatusBadRequest},
		"bad instance":  {`{"yaml":"version: 1","instance":"Bad Name"}`, http.StatusBadRequest},
		"relative dir":  {`{"yaml":"version: 1","base_dir":"rel"}`, http.StatusBadRequest},
		"invalid file":  {`{"yaml":"version: 1\nvalidators: [{name: a}, {name: a}]\n"}`, http.StatusOK},
	} {
		status, body := postTopologyTo(t, srv, "plan", tc.body)
		if status != tc.status {
			t.Errorf("%s: status = %d, want %d: %s", name, status, tc.status, body)
		}
	}
}
