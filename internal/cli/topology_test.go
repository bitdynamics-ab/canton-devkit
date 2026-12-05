package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errw bytes.Buffer
	code := New(&out, &errw, "test", "").Run(args)
	return code, out.String(), errw.String()
}

func writeTopology(t *testing.T, dir, src string) string {
	t.Helper()
	path := filepath.Join(dir, "localnet.yaml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTopologyValidate_PrintsIssuesWithFileLineAndColumn(t *testing.T) {
	path := writeTopology(t, t.TempDir(), `version: 1
spliceVersion: 0.10.1
validators:
  - name: a
    partys: []
`)
	code, out, _ := runCLI(t, "localnet", "topology", "validate", path)
	want := path + ":2:1: warning: spliceVersion: 0.10.1 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4)\n" +
		path + `:5:5: error: validators[0].partys: unknown key (did you mean "parties"?)` + "\n" +
		"1 error, 1 warning\n"
	if code != 1 || out != want {
		t.Errorf("exit %d, output:\n%s\nwant:\n%s", code, out, want)
	}
}

func TestTopologyValidate_WarningsPassUnlessStrict(t *testing.T) {
	path := writeTopology(t, t.TempDir(), "version: 1\nspliceVersion: 0.10.1\n")
	if code, out, _ := runCLI(t, "localnet", "topology", "validate", path); code != 0 || !strings.HasSuffix(out, "0 errors, 1 warning\n") {
		t.Errorf("lenient: exit %d\n%s", code, out)
	}
	if code, _, _ := runCLI(t, "localnet", "topology", "validate", "--strict", path); code != 1 {
		t.Errorf("strict: exit %d, want 1", code)
	}
	if code, _, _ := runCLI(t, "localnet", "topology", "validate", "--splice", "0.10.4", path); code != 0 {
		t.Errorf("--splice 0.10.4: exit %d, want 0", code)
	}
	if code, _, _ := runCLI(t, "localnet", "topology", "validate", "--splice", "0.8.3", path); code != 1 {
		t.Errorf("--splice 0.8.3: exit %d, want 1", code)
	}
}

func TestTopologyValidate_JSONMatchesTheAPIReport(t *testing.T) {
	dir := t.TempDir()
	src := "version: 1\npackages: [{dar: app.dar}]\n"
	path := writeTopology(t, dir, src)
	code, out, _ := runCLI(t, "localnet", "topology", "validate", "--format", "json", path)
	var got types.TopologyValidateResponse
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if code != 1 || got.Valid || len(got.Issues) != 1 || got.Issues[0].Code != topology.CodeNotFound || !strings.Contains(got.Issues[0].Message, dir) {
		t.Errorf("exit %d, report %+v", code, got)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.dar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLI(t, "localnet", "topology", "validate", "--format", "json", path); code != 0 {
		t.Errorf("with the DAR next to the file: exit %d", code)
	}
}

func TestTopologyValidate_LooksInTheWorkingDirectoryToo(t *testing.T) {
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "app.dar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := writeTopology(t, t.TempDir(), "version: 1\npackages: [{dar: app.dar}]\n")
	t.Chdir(work)
	if code, out, _ := runCLI(t, "localnet", "topology", "validate", path); code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestTopologyValidate_UserErrors(t *testing.T) {
	path := writeTopology(t, t.TempDir(), "version: 1\n")
	for _, args := range [][]string{
		{"localnet", "topology", "validate", filepath.Join(t.TempDir(), "missing.yaml")},
		{"localnet", "topology", "validate", "--format", "yaml", path},
		{"localnet", "topology", "validate"},
	} {
		if code, _, _ := runCLI(t, args...); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
	}
	empty := writeTopology(t, t.TempDir(), "")
	if code, out, _ := runCLI(t, "localnet", "topology", "validate", empty); code != 1 || out != empty+": error: the file is empty\n1 error, 0 warnings\n" {
		t.Errorf("empty file: exit %d\n%s", code, out)
	}
}

func TestTopologySchema_PrintsTheSchema(t *testing.T) {
	code, out, _ := runCLI(t, "localnet", "topology", "schema")
	if code != 0 || out != string(topology.JSONSchema()) {
		t.Errorf("exit %d, output differs from topology.JSONSchema", code)
	}
}

func TestTopologyInit_WritesAndRefusesToOverwrite(t *testing.T) {
	t.Chdir(t.TempDir())
	code, out, _ := runCLI(t, "localnet", "topology", "init")
	want, _ := topology.InitYAML("default")
	got, err := os.ReadFile("localnet.yaml")
	if code != 0 || err != nil || !bytes.Equal(got, want) || out != "Wrote localnet.yaml from the default profile.\n" {
		t.Fatalf("exit %d, %v, stdout %q", code, err, out)
	}
	code, _, errw := runCLI(t, "localnet", "topology", "init", "--profile", "multi-sync")
	if code != 1 || errw != "localnet.yaml already exists; pass --force to overwrite it\n" {
		t.Errorf("second init: exit %d, stderr %q", code, errw)
	}
	if code, _, _ := runCLI(t, "localnet", "topology", "init", "--profile", "multi-sync", "--force"); code != 0 {
		t.Errorf("--force: exit %d", code)
	}
	want, _ = topology.InitYAML("multi-sync")
	if got, _ := os.ReadFile("localnet.yaml"); !bytes.Equal(got, want) {
		t.Errorf("--force did not overwrite:\n%s", got)
	}
	if code, _, _ := runCLI(t, "localnet", "topology", "validate", "--strict", "localnet.yaml"); code != 0 {
		t.Errorf("init output does not validate: exit %d", code)
	}
}

func TestTopologyInit_StdoutAndErrors(t *testing.T) {
	code, out, _ := runCLI(t, "localnet", "topology", "init", "--out", "-", "--profile", "multi-sync")
	want, _ := topology.InitYAML("multi-sync")
	if code != 0 || out != string(want) {
		t.Errorf("stdout: exit %d\n%s", code, out)
	}
	if code, _, errw := runCLI(t, "localnet", "topology", "init", "--profile", "tiny", "--out", "-"); code != 1 || !strings.Contains(errw, `unknown built-in topology "tiny"`) {
		t.Errorf("unknown profile: exit %d, %q", code, errw)
	}
	if code, _, _ := runCLI(t, "localnet", "topology", "init", "--out", filepath.Join(t.TempDir(), "no", "such", "dir.yaml")); code != 1 {
		t.Errorf("unwritable path: exit %d", code)
	}
	if code := New(io.Discard, io.Discard, "test", "").Run([]string{"localnet", "topology", "extra"}); code == 0 {
		t.Error("topology accepted an unknown subcommand")
	}
	if code, out, _ := runCLI(t, "localnet", "topology"); code != 0 || !strings.Contains(out, "validate") || !strings.Contains(out, "init") {
		t.Errorf("topology without a subcommand: exit %d\n%s", code, out)
	}
}
