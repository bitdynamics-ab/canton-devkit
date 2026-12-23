package localnetconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func checkLines(r types.LocalNetConfigValidateResponse) []string {
	var out []string
	for _, i := range r.Issues {
		out = append(out, Issue{Path: i.Path, Line: i.Line, Column: i.Column, Message: i.Severity + " " + i.Message}.String())
	}
	return out
}

func TestCheckMergesLoaderAndValidatorIssuesInFileOrder(t *testing.T) {
	r := Check([]byte(`version: 1
spliceVersion: 0.10.1
validators:
  - name: a
    partys: []
    synchronizers: [{name: nope}]
`), CheckOptions{})
	want := []string{
		"2:1: spliceVersion: warning 0.10.1 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4, 0.10.6, 0.11.0; qualified: 0.10.2)",
		`5:5: validators[0].partys: error unknown key (did you mean "parties"?)`,
		`6:22: validators[0].synchronizers[0].name: error unknown synchronizer "nope" (no dedicatedSynchronizers are declared)`,
	}
	if got := checkLines(r); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("issues:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if r.Valid || r.Errors != 2 || r.Warnings != 1 || r.SchemaVersion != types.SchemaVersion {
		t.Errorf("summary = %+v", r)
	}
}

func TestCheckStrictFailsOnWarnings(t *testing.T) {
	src := []byte("version: 1\nspliceVersion: 0.10.1\n")
	if r := Check(src, CheckOptions{}); !r.Valid || r.Warnings != 1 {
		t.Errorf("lenient = %+v", r)
	}
	if r := Check(src, CheckOptions{Strict: true}); r.Valid {
		t.Errorf("strict = %+v", r)
	}
	if r := Check([]byte("version: 1\n"), CheckOptions{Strict: true}); !r.Valid || r.Issues == nil {
		t.Errorf("clean strict = %+v", r)
	}
}

func TestCheckSpliceOverrideReplacesTheFileVersion(t *testing.T) {
	r := Check([]byte("version: 1\nsplice: 0.10.4\n"), CheckOptions{SpliceVersion: "0.8.3"})
	if got := checkLines(r); len(got) != 1 || !strings.HasPrefix(got[0], "2:1: spliceVersion: error 0.8.3 cannot be used") {
		t.Errorf("issues = %v", got)
	}
	r = Check([]byte("version: 1\n"), CheckOptions{SpliceVersion: "0.10.2"})
	if !r.Valid || len(r.Issues) != 0 {
		t.Errorf("override on a file without spliceVersion = %+v", r)
	}
}

func TestCheckLooksForPackagesInTheGivenDirectories(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.dar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	src := []byte("version: 1\npackages: [{dar: app.dar}]\n")
	if r := Check(src, CheckOptions{}); !r.Valid {
		t.Errorf("without dirs = %+v", r)
	}
	if r := Check(src, CheckOptions{Dirs: []string{dir}}); !r.Valid {
		t.Errorf("with the DAR's dir = %+v", r)
	}
	if r := Check(src, CheckOptions{Dirs: []string{t.TempDir()}}); r.Valid || r.Issues[0].Code != CodeNotFound {
		t.Errorf("with another dir = %+v", r)
	}
}

func TestCheckReportsSyntaxErrorsWithoutValidating(t *testing.T) {
	r := Check([]byte("version: [1\n"), CheckOptions{})
	if r.Valid || r.Errors != 1 || r.Issues[0].Code != CodeSyntax {
		t.Errorf("syntax = %+v", r)
	}
	r = Check(nil, CheckOptions{})
	if r.Valid || r.Issues[0].Message != "the file is empty" {
		t.Errorf("empty = %+v", r)
	}
}

func TestInitYAMLPointsEditorsAtTheSchema(t *testing.T) {
	for _, name := range Builtins() {
		data, err := InitYAML(name)
		if err != nil {
			t.Fatal(err)
		}
		first, _, _ := bytes.Cut(data, []byte("\n"))
		if string(first) != "# yaml-language-server: $schema="+SchemaURL {
			t.Errorf("%s: first line = %q", name, first)
		}
		if r := Check(data, CheckOptions{Strict: true}); !r.Valid {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if _, err := InitYAML("tiny"); err == nil {
		t.Error("InitYAML accepted an unknown profile")
	}
	if data, _ := InitYAML("default"); bytes.Contains(data, []byte("spliceVersion")) {
		t.Errorf("with a qualified default the init file pins a version:\n%s", data)
	}
}

func TestInitYAMLPinsTheNewestTargetBeforeAReleaseQualifies(t *testing.T) {
	withQualified(t)
	newest, _ := newestIn(splice.Supported(), qualificationTargets)
	for _, name := range Builtins() {
		data, _ := InitYAML(name)
		if !bytes.Contains(data, []byte("\nversion: 1\nspliceVersion: "+newest+"\n")) {
			t.Errorf("%s:\n%s", name, data)
		}
		r := Check(data, CheckOptions{})
		if !r.Valid || r.Warnings != 1 || !strings.Contains(r.Issues[0].Message, "has not passed the acceptance run") {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestBuiltinsReportCarriesTheInitFiles(t *testing.T) {
	r := BuiltinsReport()
	if r.SchemaVersion != types.SchemaVersion || len(r.Builtins) != len(Builtins()) {
		t.Fatalf("report = %+v", r)
	}
	for i, b := range r.Builtins {
		want, _ := InitYAML(Builtins()[i])
		if b.Name != Builtins()[i] || b.YAML != string(want) {
			t.Errorf("builtins[%d] = %+v", i, b)
		}
	}
}

const labConfig = "version: 1\nname: lab\nspliceVersion: 0.10.2\nvalidators: [{name: app-provider}, {name: app-user}]\n"

func TestPlanReportComparesWithTheRegisteredInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(registry.NewState("lab", "0.10.2")); err != nil {
		t.Fatal(err)
	}
	if r := PlanReport([]byte(labConfig), PlanOptions{}); r.Changes != nil {
		t.Errorf("compared without a baseline reader: %+v", r.Changes)
	}
	same := PlanReport([]byte(labConfig), PlanOptions{Baseline: InstanceBaseline})
	if !same.Valid || same.SchemaVersion != types.SchemaVersion || same.Plan == nil || same.Plan.Instance != "lab" || same.Changes == nil || same.Changes.Class != ChangeNone || same.Changes.Basis != BasisInferred {
		t.Errorf("same = %+v", same)
	}
	grown := PlanReport([]byte(strings.NewReplacer("name: lab\n", "", "{name: app-user}]", "{name: app-user}, {name: trader}]").Replace(labConfig)), PlanOptions{Instance: "lab", Baseline: InstanceBaseline})
	if grown.Changes == nil || grown.Changes.Class != ChangeRestart || grown.Changes.Instance != "lab" || grown.Changes.Items[0].Path != "validators.trader" {
		t.Errorf("grown = %+v", grown.Changes)
	}
	fresh := PlanReport([]byte(labConfig), PlanOptions{Instance: "fresh", Baseline: InstanceBaseline})
	if !fresh.Valid || fresh.Plan == nil || fresh.Plan.Instance != "fresh" || fresh.Changes != nil {
		t.Errorf("fresh = %+v", fresh)
	}
}

func TestPlanReportKeepsTheVersionOfTheRegisteredInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	withQualified(t, "0.10.2", "0.11.0")
	if err := registry.Write(registry.NewState("lab", "0.10.2")); err != nil {
		t.Fatal(err)
	}
	src := []byte(strings.Replace(labConfig, "spliceVersion: 0.10.2\n", "", 1))
	r := PlanReport(src, PlanOptions{Baseline: InstanceBaseline})
	if !r.Valid || r.Plan == nil || r.Plan.SpliceVersion != "0.10.2" || r.Changes == nil || r.Changes.Class != ChangeNone {
		t.Errorf("registered: plan %+v, changes %+v", r.Plan, r.Changes)
	}
	r = PlanReport(src, PlanOptions{Instance: "fresh", Baseline: InstanceBaseline})
	if !r.Valid || r.Plan == nil || r.Plan.SpliceVersion != "0.11.0" {
		t.Errorf("not registered: plan %+v", r.Plan)
	}
}

func TestPlanReportWarnsWhenTheInstanceStateIsUnreadable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", root)
	writeFile(t, filepath.Join(root, "lab", "state.json"), "{")
	r := PlanReport([]byte(labConfig), PlanOptions{Baseline: InstanceBaseline})
	if !r.Valid || r.Plan == nil || r.Changes != nil || len(r.Issues) != 1 || r.Issues[0].Code != CodeInstance || r.Issues[0].Severity != string(SeverityWarning) || !strings.Contains(r.Issues[0].Message, "not compared with instance lab") {
		t.Errorf("report = %+v", r)
	}
}

func TestPlanReportPinsTheInstanceVersionAndFlagsARemoteHost(t *testing.T) {
	src := "version: 1\nname: lab\nremote: {host: vps.example.com, user: ops}\nvalidators: [{name: app-provider}, {name: app-user}]\n"
	r := PlanReport([]byte(src), PlanOptions{Baseline: func(name string) (Baseline, error) {
		return Baseline{SpliceVersion: "0.10.3"}, nil
	}})
	if !r.Valid || r.Plan == nil || r.Plan.SpliceVersion != "0.10.3" || r.Changes != nil {
		t.Fatalf("report = %+v", r)
	}
	var remote []types.LocalNetConfigIssue
	for _, i := range r.Issues {
		if i.Code == CodeRemote {
			remote = append(remote, i)
		}
	}
	if len(remote) != 1 || remote[0].Line != 3 || remote[0].Severity != string(SeverityWarning) || !strings.Contains(remote[0].Message, "vps.example.com") || !strings.Contains(remote[0].Message, "--ignore-remote") {
		t.Fatalf("remote issues = %+v", remote)
	}

	r = PlanReport([]byte(src), PlanOptions{Baseline: func(name string) (Baseline, error) {
		return Baseline{SpliceVersion: "0.10.3", RunsHere: true}, nil
	}})
	for _, i := range r.Issues {
		if i.Code == CodeRemote {
			t.Fatalf("an instance that runs on its remote host still gets %+v", i)
		}
	}
}

func TestPlanReportStopsAtInvalidFiles(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	r := PlanReport([]byte("version: 1\nvalidators: [{name: a}, {name: a}]\n"), PlanOptions{})
	if r.Valid || r.Plan != nil || len(r.Issues) == 0 {
		t.Errorf("report = %+v", r)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "gap", "multi-package.yaml"), "packages: [./missing]\n")
	broken := PlanReport([]byte("version: 1\npackages: [{project: gap}]\n"), PlanOptions{Dirs: []string{dir}})
	if broken.Valid || broken.Plan == nil || len(broken.Issues) != 1 || broken.Issues[0].Path != "packages[0].project" {
		t.Errorf("broken = %+v", broken)
	}
}
