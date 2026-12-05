package topology

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
)

func checkLines(r types.TopologyValidateResponse) []string {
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
		"2:1: spliceVersion: warning 0.10.1 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4)",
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
	r = Check([]byte("version: 1\n"), CheckOptions{SpliceVersion: "0.10.4"})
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
