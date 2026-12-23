package config

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux, nil, Deps{})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func postValidate(t *testing.T, srv *httptest.Server, body string) (int, []byte) {
	t.Helper()
	return postTo(t, srv, "validate", body)
}

func postTo(t *testing.T, srv *httptest.Server, verb, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(srv.URL+"/api/config/"+verb, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

func validateBody(t *testing.T, req types.LocalNetConfigValidateRequest) string {
	t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHTTPValidate_ReturnsTheSharedReport(t *testing.T) {
	srv := newServer(t)
	src := "version: 1\nspliceVersion: 0.10.1\nvalidators: [{name: a, partys: []}]\n"
	for _, strict := range []bool{false, true} {
		status, body := postValidate(t, srv, validateBody(t, types.LocalNetConfigValidateRequest{YAML: src, Strict: strict}))
		if status != http.StatusOK {
			t.Fatalf("status = %d: %s", status, body)
		}
		var got types.LocalNetConfigValidateResponse
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		want := localnetconfig.Check([]byte(src), localnetconfig.CheckOptions{Strict: strict})
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Errorf("strict=%v: response\n%s\nwant\n%s", strict, gotJSON, wantJSON)
		}
	}
}

func TestHTTPValidate_AppliesSpliceAndBaseDir(t *testing.T) {
	srv := newServer(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.dar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\npackages: [{dar: app.dar}, {dar: missing.dar}]\n"
	_, body := postValidate(t, srv, validateBody(t, types.LocalNetConfigValidateRequest{YAML: src, BaseDir: dir, SpliceVersion: "0.8.3"}))
	var got types.LocalNetConfigValidateResponse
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

func TestHTTPValidate_RejectsBadRequests(t *testing.T) {
	srv := newServer(t)
	big := validateBody(t, types.LocalNetConfigValidateRequest{YAML: strings.Repeat("#", bodyMax)})
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"not json":         {"{", http.StatusBadRequest, httpjson.ErrCodeInvalidRequest},
		"unknown field":    {`{"yaml":"version: 1","file":"x"}`, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest},
		"relative dir":     {`{"yaml":"version: 1","base_dir":"rel"}`, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest},
		"over the limit":   {big, http.StatusRequestEntityTooLarge, httpjson.ErrCodeRequestTooLarge},
		"empty yaml is ok": {`{"yaml":""}`, http.StatusOK, ""},
	} {
		status, body := postValidate(t, srv, tc.body)
		if status != tc.status {
			t.Errorf("%s: status = %d, want %d: %s", name, status, tc.status, body)
			continue
		}
		var e httpjson.ErrorBody
		_ = json.Unmarshal(body, &e)
		if e.Code != tc.code {
			t.Errorf("%s: code = %q, want %q", name, e.Code, tc.code)
		}
	}
}

func TestHTTPBuiltinsAndSchema(t *testing.T) {
	srv := newServer(t)
	resp, err := http.Get(srv.URL + "/api/config/builtins")
	if err != nil {
		t.Fatal(err)
	}
	var builtins types.LocalNetConfigBuiltinsResponse
	err = json.NewDecoder(resp.Body).Decode(&builtins)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("builtins: %d %v", resp.StatusCode, err)
	}
	want := localnetconfig.BuiltinsReport()
	if len(builtins.Builtins) != len(want.Builtins) || builtins.Builtins[1] != want.Builtins[1] || builtins.SchemaVersion != types.SchemaVersion {
		t.Errorf("builtins = %+v", builtins)
	}

	resp, err = http.Get(srv.URL + "/api/config/schema")
	if err != nil {
		t.Fatal(err)
	}
	var schema, wantSchema map[string]any
	err = json.NewDecoder(resp.Body).Decode(&schema)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("schema: %d %v %s", resp.StatusCode, err, resp.Header.Get("Content-Type"))
	}
	_ = json.Unmarshal(localnetconfig.JSONSchema(), &wantSchema)
	gotJSON, _ := json.Marshal(schema)
	wantJSON, _ := json.Marshal(wantSchema)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Error("GET /api/config/schema differs from localnetconfig.JSONSchema")
	}
}

func TestHTTPPlan_ReturnsTheSharedPlan(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(registry.NewState("lab", "0.10.2")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.dar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newServer(t)
	src := "version: 1\nspliceVersion: 0.10.2\nvalidators: [{name: app-provider}, {name: app-user}, {name: trader}]\npackages: [{dar: app.dar}]\n"
	body, _ := json.Marshal(types.LocalNetConfigPlanRequest{YAML: src, BaseDir: dir, Instance: "lab"})
	status, resp := postTo(t, srv, "plan", string(body))
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, resp)
	}
	want, _ := json.Marshal(planReport([]byte(src), "lab", []string{dir}))
	var compact bytes.Buffer
	if err := json.Compact(&compact, resp); err != nil || !bytes.Equal(compact.Bytes(), want) {
		t.Errorf("response\n%s\nwant\n%s", resp, want)
	}
	var got types.LocalNetConfigPlanResponse
	if err := json.Unmarshal(resp, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Valid || got.Changes == nil || got.Changes.Class != localnetconfig.ChangeRestart || !got.Plan.Packages[0].DARs[0].Exists {
		t.Errorf("plan = %+v changes = %+v", got.Plan, got.Changes)
	}
}

func TestHTTPPlan_PlansAFileAsNewUnderAnUnusedName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(registry.NewState("lab", "0.8.1")); err != nil {
		t.Fatal(err)
	}
	version, _ := localnetconfig.DefaultSpliceVersion()
	srv := newServer(t)
	for instance, valid := range map[string]bool{"": false, "lab": false, "lab-2": true} {
		body, _ := json.Marshal(types.LocalNetConfigPlanRequest{YAML: "version: 1\nname: lab\n", Instance: instance})
		_, data := postTo(t, srv, "plan", string(body))
		var got types.LocalNetConfigPlanResponse
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got.Valid != valid || valid && (got.Plan == nil || got.Plan.SpliceVersion != version || got.Changes != nil) {
			t.Errorf("planned as %q: %s", instance, data)
		}
	}
}

func TestValidateAndPlan_UseTheProjectOfDpm(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	project := filepath.Join(planDir(t), "app")
	elsewhere := t.TempDir()
	t.Chdir(elsewhere)
	srv := newServer(t)
	base := "version: 1\nspliceVersion: 0.10.2\nvalidators: [{name: alpha}, {name: beta}]\n"
	validators := []string{"alpha", "beta"}
	reports := func(t *testing.T, src string) map[string]types.LocalNetConfigPlanResponse {
		t.Helper()
		path := writeConfigFile(t, elsewhere, src)
		_, out, _ := runCLI(t, "plan", "--format", "json", path)
		body, _ := json.Marshal(types.LocalNetConfigPlanRequest{YAML: src, BaseDir: elsewhere})
		status, resp := postTo(t, srv, "plan", string(body))
		if status != http.StatusOK {
			t.Fatalf("POST /api/config/plan = %d: %s", status, resp)
		}
		got := map[string]types.LocalNetConfigPlanResponse{}
		for surface, data := range map[string][]byte{"cli": []byte(out), "http": resp} {
			var r types.LocalNetConfigPlanResponse
			if err := json.Unmarshal(data, &r); err != nil {
				t.Fatalf("%s: decode %q: %v", surface, data, err)
			}
			got[surface] = r
		}
		return got
	}
	valid := func(t *testing.T, src string) map[string]bool {
		t.Helper()
		code, _, _ := runCLI(t, "validate", writeConfigFile(t, elsewhere, src))
		_, resp := postValidate(t, srv, validateBody(t, types.LocalNetConfigValidateRequest{YAML: src, BaseDir: elsewhere}))
		var r types.LocalNetConfigValidateResponse
		if err := json.Unmarshal(resp, &r); err != nil {
			t.Fatal(err)
		}
		return map[string]bool{"cli": code == 0, "http": r.Valid}
	}

	t.Setenv(localnetconfig.DamlPackageEnv, project)
	for _, src := range []string{base, base + "packages: project\n"} {
		for surface, ok := range valid(t, src) {
			if !ok {
				t.Errorf("%s validate refuses %q under dpm", surface, src)
			}
		}
		for surface, r := range reports(t, src) {
			if r.Plan == nil || len(r.Plan.Packages) != 1 {
				t.Fatalf("%s plan of %q = %+v", surface, src, r)
			}
			pkg := r.Plan.Packages[0]
			if pkg.Name != "my-app" || pkg.Path != project || !slices.Equal(pkg.UploadTo, validators) || len(pkg.DARs) != 1 || pkg.DARs[0].Name != "my-app" {
				t.Errorf("%s plan of %q packages = %+v", surface, src, pkg)
			}
		}
	}
	for surface, r := range reports(t, base+"packages: []\n") {
		if r.Plan == nil || len(r.Plan.Packages) != 0 {
			t.Errorf("%s plan ignores an explicit package list: %+v", surface, r.Plan)
		}
	}

	t.Setenv(localnetconfig.DamlPackageEnv, "")
	for surface, r := range reports(t, base) {
		if r.Plan == nil || len(r.Plan.Packages) != 0 {
			t.Errorf("%s plan without dpm = %+v", surface, r.Plan)
		}
	}
	for surface, ok := range valid(t, base+"packages: project\n") {
		if ok {
			t.Errorf("%s validate accepts packages: project without a project", surface)
		}
	}
}

func TestHTTPPlan_RejectsBadRequests(t *testing.T) {
	srv := newServer(t)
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
		status, body := postTo(t, srv, "plan", tc.body)
		if status != tc.status {
			t.Errorf("%s: status = %d, want %d: %s", name, status, tc.status, body)
		}
	}
}
