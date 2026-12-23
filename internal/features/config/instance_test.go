package config

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITHUB_STEP_SUMMARY", "")
}

func seedInstance(t *testing.T, name string, topology *registry.Topology) {
	t.Helper()
	s := registry.NewState(name, "0.10.2")
	s.Status = registry.StatusRunning
	s.Topology = topology
	s.DataDir = registry.DataDirFor(name)
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func writeSaved(t *testing.T, name, file string, data []byte) {
	t.Helper()
	path := filepath.Join(registry.DataDirFor(name), localnetconfig.DirName, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func seedFromFile(t *testing.T, name, file string) {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	report := planReport(src, name, []string{filepath.Dir(file)})
	if !report.Valid {
		t.Fatalf("issues %+v", report.Issues)
	}
	seedInstance(t, name, &registry.Topology{Profile: registry.TopologyProfileCustom, Source: file, Dirs: []string{filepath.Dir(file)}, Digest: report.Plan.Digest, Applied: report.Plan.Digest})
	plan, err := localnetconfig.EncodeSavedPlan(report.Plan, []string{"settle", "app", "empty"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	writeSaved(t, name, localnetconfig.InputFile, src)
	writeSaved(t, name, localnetconfig.PlanFile, plan)
}

func seedErrors(t *testing.T) {
	t.Helper()
	seedInstance(t, "plain", nil)
	seedInstance(t, "fresh", &registry.Topology{Digest: "sha256:fresh"})
	seedInstance(t, "lost", &registry.Topology{Digest: "sha256:lost", Applied: "sha256:lost"})
}

func verifyReport(name string, results ...types.CheckResult) types.CheckReport {
	r := types.CheckReport{
		SchemaVersion: types.SchemaVersion,
		Target:        types.CheckTarget{Kind: registry.HostKindLocal, Name: name},
		StartedAt:     "2026-12-06T10:00:00Z",
		Results:       results,
	}
	r.Summary, r.Overall = check.Summarize(results)
	return r
}

var (
	hosted  = types.CheckResult{ID: "declared.party.provider.alice", Suite: "declared", Name: "alice on provider", Status: types.CheckPass, Message: "hosted"}
	short   = types.CheckResult{ID: "declared.balance.provider.alice", Suite: "declared", Name: "alice balance", Status: types.CheckWarn, Message: "holds 40, declared at least 100"}
	missing = types.CheckResult{ID: "declared.user.provider.viewer", Suite: "declared", Name: "viewer on provider", Status: types.CheckFail, Message: "the user is missing", Remediation: []string{"canton-devkit localnet down lab", "canton-devkit localnet up lab"}}
)

type verifyCall struct {
	name string
	req  check.Request
}

func verifying(report types.CheckReport, err error) (Deps, *verifyCall) {
	call := &verifyCall{}
	return Deps{VerifyConfig: func(_ context.Context, name string, req check.Request) (types.CheckReport, error) {
		*call = verifyCall{name, req}
		return report, err
	}}, call
}

func request(t *testing.T, deps Deps, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux, nil, deps)
	rec := httptest.NewRecorder()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, reader))
	return rec
}

func TestVerify_ExitCodes(t *testing.T) {
	isolate(t)
	seedInstance(t, "lab", nil)
	healthy, warned, broken := verifyReport("lab", hosted), verifyReport("lab", hosted, short), verifyReport("lab", hosted, missing)
	for name, tt := range map[string]struct {
		report types.CheckReport
		err    error
		args   string
		code   int
		stdout string
		stderr string
	}{
		"in place":               {healthy, nil, "lab", exitcode.ExitSuccess, "declared.party.provider.alice", ""},
		"the only instance":      {healthy, nil, "--format json", exitcode.ExitSuccess, `"overall": "healthy"`, ""},
		"a warning":              {warned, nil, "lab", exitcode.ExitSuccess, "holds 40", ""},
		"a failure":              {broken, nil, "lab", exitcode.ExitCheckFailed, "canton-devkit localnet up lab", ""},
		"the report stays here":  {healthy, errors.New("save the verify report: disk full"), "lab", exitcode.ExitSuccess, "hosted", "Warning: save the verify report: disk full"},
		"unknown instance":       {types.CheckReport{}, registry.ErrNotFound, "lab", exitcode.ExitUserError, "", `No instance named "lab" is registered.`},
		"a plain instance":       {types.CheckReport{}, localnetconfig.ErrNotFromFile, "lab", exitcode.ExitUserError, "", "lab: the instance was not created from a LocalNet config; create one with `canton-devkit localnet up <name> --file <file>`"},
		"no up has finished":     {types.CheckReport{}, localnetconfig.ErrNotApplied, "lab", exitcode.ExitUserError, "", "run `canton-devkit localnet up lab`"},
		"nothing declared":       {types.CheckReport{}, &check.UnknownSelectorError{Pattern: "declared.*"}, "lab", exitcode.ExitUserError, "", "lab: its LocalNet config declares nothing to verify"},
		"the checks cannot run":  {types.CheckReport{}, errors.New("two checks named host.docker"), "lab", exitcode.ExitRuntimeFailure, "", "two checks named host.docker"},
		"the name given twice":   {healthy, nil, "lab --name lab", exitcode.ExitUserError, "", "not both"},
		"an unknown format":      {healthy, nil, "lab --format yaml", exitcode.ExitUserError, "", "--format must be one of table,json,junit,github"},
		"a name that is invalid": {healthy, nil, "Bad_Name", exitcode.ExitUserError, "", "Bad_Name"},
	} {
		t.Run(name, func(t *testing.T) {
			deps, _ := verifying(tt.report, tt.err)
			code, out, errw := runWith(t, deps, append([]string{"verify"}, strings.Fields(tt.args)...)...)
			if code != tt.code || !strings.Contains(out, tt.stdout) || !strings.Contains(errw, tt.stderr) {
				t.Errorf("exit %d, want %d\nstdout: %s\nstderr: %s", code, tt.code, out, errw)
			}
		})
	}
}

type recordingSink map[string]int

func (s recordingSink) Inc(chart, bucket string) { s[chart+" "+bucket]++ }
func (recordingSink) Persist()                   {}

func TestVerify_PassesTheFlagsAndWritesTheReport(t *testing.T) {
	isolate(t)
	seedInstance(t, "lab", nil)
	recorded := recordingSink{}
	telemetry.Install(recorded)
	t.Cleanup(func() { telemetry.Install(nil) })
	file := filepath.Join(t.TempDir(), "verify.xml")
	deps, call := verifying(verifyReport("lab", hosted, missing), nil)
	code, out, errw := runWith(t, deps, "verify", "--name", "lab", "--format", "junit", "--junit-file", file, "--strict-balances", "--strict-vetting")
	if code != exitcode.ExitCheckFailed || !reflect.DeepEqual(*call, verifyCall{"lab", check.Request{StrictBalances: true, StrictVetting: true}}) {
		t.Fatalf("exit %d, call %+v: %s", code, call, errw)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for what, doc := range map[string]string{"stdout": out, "--junit-file": string(data)} {
		if !strings.Contains(doc, `name="canton-devkit config verify"`) || !strings.Contains(doc, "the user is missing") {
			t.Errorf("%s:\n%s", what, doc)
		}
	}
	if len(recorded) != 1 || recorded["dpm/check_fail declared.user"] != 1 {
		t.Errorf("recorded %v", recorded)
	}
}

func TestVerify_AnInterruptExitsThree(t *testing.T) {
	isolate(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	deps, _ := verifying(types.CheckReport{}, context.Canceled)
	var out, errw bytes.Buffer
	if code := runVerify(ctx, &out, &errw, deps, "lab", verifyOptions{}); code != exitcode.ExitTimeout || out.Len() > 0 {
		t.Errorf("exit %d\n%s%s", code, out.String(), errw.String())
	}
}

func TestHTTPVerify_PassesStrictnessAndReturnsTheReport(t *testing.T) {
	isolate(t)
	const path = "/api/instances/lab/config/verify"
	want := verifyReport("lab", hosted, missing)
	deps, call := verifying(want, nil)
	rec := request(t, deps, http.MethodPost, path, `{"strict_vetting":true}`)
	var got types.CheckReport
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || !reflect.DeepEqual(got, want) {
		t.Fatalf("status %d, %v: %s", rec.Code, err, rec.Body)
	}
	if !reflect.DeepEqual(*call, verifyCall{"lab", check.Request{StrictVetting: true}}) {
		t.Errorf("call %+v", call)
	}
	if rec := request(t, deps, http.MethodPost, path, ""); rec.Code != http.StatusOK || !reflect.DeepEqual(call.req, check.Request{}) {
		t.Errorf("no body: status %d, call %+v", rec.Code, call)
	}

	seedInstance(t, "lab", nil)
	_, out, _ := runWith(t, deps, "verify", "lab", "--format", "json")
	var cli types.CheckReport
	if err := json.Unmarshal([]byte(out), &cli); err != nil || !reflect.DeepEqual(cli, got) {
		t.Errorf("the command prints another report, %v:\n%s", err, out)
	}

	rec = request(t, deps, http.MethodPost, path+"?format=junit", `{"strict_balances":true}`)
	var doc struct {
		Name     string `xml:"name,attr"`
		Failures int    `xml:"failures,attr"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil || rec.Header().Get("Content-Type") != "application/xml; charset=utf-8" {
		t.Fatalf("status %d, content type %q: %v", rec.Code, rec.Header().Get("Content-Type"), err)
	}
	if doc.Name != "canton-devkit config verify" || doc.Failures != 1 || !call.req.StrictBalances {
		t.Errorf("junit %+v, call %+v", doc, call)
	}
	for _, bad := range []struct{ path, body string }{{path + "?format=github", ""}, {path, `{"strict":true}`}, {"/api/instances/Bad!/config/verify", ""}} {
		if rec := request(t, deps, http.MethodPost, bad.path, bad.body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s: status %d", bad.path, bad.body, rec.Code)
		}
	}
}

func TestHTTPVerify_Errors(t *testing.T) {
	isolate(t)
	for want, err := range map[int][]error{
		http.StatusNotFound:            {registry.ErrNotFound},
		http.StatusConflict:            {localnetconfig.ErrNotFromFile, localnetconfig.ErrNotApplied, &check.UnknownSelectorError{Pattern: "declared.*"}},
		http.StatusInternalServerError: {errors.New("boom")},
	} {
		for _, err := range err {
			deps, _ := verifying(types.CheckReport{}, err)
			if rec := request(t, deps, http.MethodPost, "/api/instances/lab/config/verify", ""); rec.Code != want {
				t.Errorf("%v: status %d, want %d", err, rec.Code, want)
			}
		}
	}
	deps, _ := verifying(verifyReport("lab", hosted), errors.New("save the verify report: disk full"))
	if rec := request(t, deps, http.MethodPost, "/api/instances/lab/config/verify", ""); rec.Code != http.StatusOK {
		t.Errorf("a report that is not saved: status %d", rec.Code)
	}
}

func TestStatus_PrintsThePlanAndTheLastVerify(t *testing.T) {
	isolate(t)
	dir := planDir(t)
	file := writeConfigFile(t, dir, planFixture)
	seedFromFile(t, "lab", file)
	if err := os.RemoveAll(filepath.Join(dir, "app")); err != nil {
		t.Fatal(err)
	}
	code, out, errw := runCLI(t, "status", "lab")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errw)
	}
	hasLines(t, out,
		"lab · Splice 0.10.2 · running",
		"LocalNet config: "+file,
		"trader        generated  2     6201    6202   6275  global, private-sync-1",
		"alice  provider   100      global, private-sync-1",
		"settle   private-sync-1  provider, trader",
		"Not verified yet: canton-devkit localnet config verify lab",
	)
	for _, want := range []string{"my-app-1.2.0.dar (source is gone)", "  settle.dar  "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	saved, err := json.Marshal(verifyReport("lab", hosted, missing, short))
	if err != nil {
		t.Fatal(err)
	}
	writeSaved(t, "lab", localnetconfig.VerifyFile, saved)
	_, out, _ = runCLI(t, "status")
	want := "Last verify 2026-12-06T10:00:00Z: unhealthy · 1 passed, 1 failed, 1 warned, 0 skipped\n" +
		"  fail declared.user.provider.viewer  the user is missing\n" +
		"  warn declared.balance.provider.alice  holds 40, declared at least 100\n"
	if !strings.HasSuffix(out, want) || strings.Contains(out, hosted.ID) {
		t.Errorf("last verify:\n%s", out)
	}

	_, out, _ = runCLI(t, "status", "--name", "lab", "--format", "json")
	var cli, api types.LocalNetConfigStatusResponse
	if err := json.Unmarshal([]byte(out), &cli); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	rec := request(t, Deps{}, http.MethodGet, "/api/instances/lab/config", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &api); err != nil || rec.Code != http.StatusOK || !reflect.DeepEqual(cli, api) {
		t.Fatalf("status %d, %v: %s", rec.Code, err, rec.Body)
	}
	if api.SchemaVersion != types.SchemaVersion || api.Instance != "lab" || api.Source != file || api.LastVerify == nil || api.LastVerify.Overall != types.CheckUnhealthy {
		t.Errorf("response %+v", api)
	}
	if settle, app := api.Plan.Packages[0].DARs[0], api.Plan.Packages[1].DARs[0]; !settle.Exists || app.Exists {
		t.Errorf("DARs %+v, %+v", settle, app)
	}
}

func TestStatus_Errors(t *testing.T) {
	isolate(t)
	seedErrors(t)
	for name, want := range map[string]struct {
		code, status int
		text         string
	}{
		"gone":  {exitcode.ExitUserError, http.StatusNotFound, `No instance named "gone" is registered.`},
		"plain": {exitcode.ExitUserError, http.StatusConflict, "plain: the instance was not created from a LocalNet config"},
		"fresh": {exitcode.ExitUserError, http.StatusConflict, "run `canton-devkit localnet up fresh`"},
		"lost":  {exitcode.ExitRuntimeFailure, http.StatusInternalServerError, "its saved plan is missing"},
	} {
		if code, _, errw := runCLI(t, "status", name); code != want.code || !strings.Contains(errw, want.text) {
			t.Errorf("%s: exit %d, stderr %q", name, code, errw)
		}
		if rec := request(t, Deps{}, http.MethodGet, "/api/instances/"+name+"/config", ""); rec.Code != want.status {
			t.Errorf("%s: status %d, want %d", name, rec.Code, want.status)
		}
	}
	for _, args := range []string{"lab --format yaml", "lab --name lab", "Bad_Name", ""} {
		if code, _, errw := runCLI(t, append([]string{"status"}, strings.Fields(args)...)...); code != exitcode.ExitUserError || errw == "" {
			t.Errorf("status %s: exit %d, stderr %q", args, code, errw)
		}
	}
}

func TestInstanceCommands_FindTheSavedFilesOfAMovedRegistry(t *testing.T) {
	isolate(t)
	file := writeConfigFile(t, planDir(t), planFixture)
	seedFromFile(t, "lab", file)
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(registry.Root(), moved); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CANTON_DEVKIT_REGISTRY", moved)
	for command, want := range map[string]string{"status lab": "lab · Splice 0.10.2 · running", "export lab": planFixture, "plan --name lab " + file: "no changes"} {
		if code, out, errw := runCLI(t, strings.Fields(command)...); code != 0 || !strings.Contains(strings.ToLower(out), strings.ToLower(want)) {
			t.Errorf("%s: exit %d\n%s%s", command, code, out, errw)
		}
	}
}

func TestStatusJSON_TheSavedFixtureStillDecodes(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(fixture))
	dec.DisallowUnknownFields()
	var st types.LocalNetConfigStatusResponse
	if err := dec.Decode(&st); err != nil {
		t.Fatalf("the saved output no longer decodes: %v", err)
	}
	if st.Plan == nil || st.LastVerify == nil {
		t.Fatalf("decoded %+v", st)
	}
	again, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != strings.TrimSpace(string(fixture)) {
		t.Errorf("a field changed its name, type or presence:\n%s", again)
	}
}

func TestExport_WritesTheSavedCopy(t *testing.T) {
	isolate(t)
	dir := planDir(t)
	file := writeConfigFile(t, dir, planFixture)
	seedFromFile(t, "lab", file)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if code, out, errw := runCLI(t, "export", "lab"); code != 0 || out != planFixture {
		t.Fatalf("exit %d: %s%s", code, out, errw)
	}
	copied := filepath.Join(t.TempDir(), "copy.yaml")
	wrote := "Wrote the LocalNet config of lab to " + copied + "\n"
	if code, out, _ := runCLI(t, "export", "-o", copied); code != 0 || out != wrote {
		t.Errorf("exit %d: %s", code, out)
	}
	if data, err := os.ReadFile(copied); err != nil || string(data) != planFixture {
		t.Errorf("--out wrote %q, %v", data, err)
	}

	const edited = "version: 1\n"
	if err := os.WriteFile(copied, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errw := runCLI(t, "export", "-o", copied)
	if data, err := os.ReadFile(copied); code != exitcode.ExitUserError || out != "" || !strings.Contains(errw, "pass --force to overwrite it") || err != nil || string(data) != edited {
		t.Errorf("an existing file: exit %d, %s%s, now %q", code, out, errw, data)
	}
	code, out, errw = runCLI(t, "export", "-o", copied, "--force")
	if data, err := os.ReadFile(copied); code != 0 || out != wrote || err != nil || string(data) != planFixture {
		t.Errorf("--force: exit %d, %s%s, now %q", code, out, errw, data)
	}
	t.Chdir(t.TempDir())
	if code, out, errw := runCLI(t, "export", "--out", "-"); code != 0 || out != planFixture {
		t.Errorf("--out -: exit %d: %s%s", code, out, errw)
	}
	if _, err := os.Stat("-"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("--out - wrote a file: %v", err)
	}
	rec := request(t, Deps{}, http.MethodGet, "/api/instances/lab/config/export", "")
	var got types.LocalNetConfigExportResponse
	want := types.LocalNetConfigExportResponse{SchemaVersion: types.SchemaVersion, Instance: "lab", Basis: "saved", YAML: planFixture}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got != want {
		t.Errorf("status %d, %v: %s", rec.Code, err, rec.Body)
	}
}

func TestExport_APlainInstanceGetsTheFileOfWhatItRuns(t *testing.T) {
	isolate(t)
	t.Setenv(localnetconfig.DamlPackageEnv, filepath.Join(planDir(t), "app"))
	for name, tt := range map[string]struct {
		topology *registry.Topology
		app      bool
	}{
		"demo":  {nil, false},
		"multi": {&registry.Topology{Profile: registry.TopologyProfileMultiSync}, true},
	} {
		seedInstance(t, name, tt.topology)
		resp, err := exportOf(name)
		if err != nil || resp.Basis != "inferred" || !strings.HasPrefix(resp.YAML, "version: 1\nname: "+name+"\nspliceVersion: 0.10.2\n") || strings.Contains(resp.YAML, "app-synchronizer") != tt.app {
			t.Fatalf("%s: %+v, %v", name, resp, err)
		}
		if r := planReport([]byte(resp.YAML), "", nil); !r.Valid || r.Changes == nil || r.Changes.Instance != name || len(r.Changes.Items) > 0 {
			t.Errorf("%s: the exported file changes the instance: %+v", name, r)
		}
	}
}

func TestExport_Errors(t *testing.T) {
	isolate(t)
	seedErrors(t)
	if code, _, errw := runCLI(t, "export", "gone"); code != exitcode.ExitUserError || !strings.Contains(errw, `No instance named "gone" is registered.`) {
		t.Errorf("an unknown instance: exit %d, %q", code, errw)
	}
	if code, _, errw := runCLI(t, "export", "lost"); code != exitcode.ExitRuntimeFailure || !strings.Contains(errw, "its copy cannot be read") {
		t.Errorf("a lost copy: exit %d, %q", code, errw)
	}
	if code, _, _ := runCLI(t, "export", "plain", "--out", filepath.Join(t.TempDir(), "gone", "lab.yaml")); code != exitcode.ExitRuntimeFailure {
		t.Errorf("no folder for --out: exit %d", code)
	}
	if code, _, _ := runCLI(t, "export", "plain", "--name", "plain"); code != exitcode.ExitUserError {
		t.Errorf("the name given twice: exit %d", code)
	}
	old := registry.NewState("old", "0.8.4")
	old.DataDir = registry.DataDirFor("old")
	if err := registry.Write(old); err != nil {
		t.Fatal(err)
	}
	if code, out, errw := runCLI(t, "export", "old"); code != exitcode.ExitUserError || out != "" || !strings.HasPrefix(errw, "old: no LocalNet config can describe the instance: spliceVersion: 0.8.4 cannot be used") {
		t.Errorf("a Splice version without config files: exit %d, %s%s", code, out, errw)
	}
	for name, want := range map[string]int{"gone": http.StatusNotFound, "old": http.StatusConflict, "lost": http.StatusInternalServerError, "Bad!": http.StatusBadRequest} {
		if rec := request(t, Deps{}, http.MethodGet, "/api/instances/"+name+"/config/export", ""); rec.Code != want {
			t.Errorf("%s: status %d, want %d", name, rec.Code, want)
		}
	}
}
