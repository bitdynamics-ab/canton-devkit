package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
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
	want := path + ":2:1: warning: spliceVersion: 0.10.1 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4; qualified: 0.10.2, 0.10.3, 0.10.4)\n" +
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
	src := "version: 1\nspliceVersion: 0.10.2\npackages: [{dar: app.dar}]\n"
	path := writeTopology(t, dir, src)
	code, out, _ := runCLI(t, "localnet", "topology", "validate", "--format", "json", path)
	var got types.TopologyValidateResponse
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	last := got.Issues[len(got.Issues)-1]
	if code != 1 || got.Valid || got.Errors != 1 || last.Code != topology.CodeNotFound || !strings.Contains(last.Message, dir) {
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
	path := writeTopology(t, t.TempDir(), "version: 1\nspliceVersion: 0.10.2\npackages: [{dar: app.dar}]\n")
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
	if code, out, _ := runCLI(t, "localnet", "topology", "validate", "localnet.yaml"); code != 0 || out != "0 errors, 0 warnings\n" {
		t.Errorf("init output does not validate: exit %d\n%s", code, out)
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

func planLines(out string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		lines = append(lines, strings.TrimRight(l, " "))
	}
	return lines
}

func hasLines(t *testing.T, out string, want ...string) {
	t.Helper()
	lines := planLines(out)
	for _, w := range want {
		if !slices.Contains(lines, w) {
			t.Errorf("missing line %q in:\n%s", w, out)
		}
	}
}

const planFixture = `version: 1
name: dvp-lab
spliceVersion: 0.10.2
basePort: 6000
dedicatedSynchronizers:
  private-sync-1: {}
validators:
  - name: app-provider
  - name: provider
    synchronizers: [{name: private-sync-1, priority: 1}]
    parties: [{hint: alice, amulets: 100}, {hint: bob}]
    users:
      - {id: alice-user, primaryParty: alice, rights: [CanReadAsAnyParty], parties: [{hint: alice, rights: [CanActAs]}]}
      - {id: viewer}
  - name: trader
    synchronizers: [{name: private-sync-1}]
packages:
  - dar: settle.dar
    uploadTo: [provider, trader]
    vet: {private-sync-1: [provider, trader]}
  - project: app
  - project: empty
`

func planDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for path, content := range map[string]string{
		"settle.dar":               "",
		"app/daml.yaml":            "name: my-app\nversion: 1.2.0\n",
		"empty/multi-package.yaml": "packages: []\n",
	} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTopologyPlan_PrintsTheNodesPortsAndPackages(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	path := writeTopology(t, planDir(t), planFixture)
	code, out, errw := runCLI(t, "localnet", "topology", "plan", path)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errw)
	}
	hasLines(t, out,
		"dvp-lab · Splice 0.10.2 · upstream roles: sv on, app-provider on, app-user off",
		"sv            upstream   -     6011    6012   6015  global",
		"app-provider  upstream   -     6021    6022   6025  global",
		"provider      generated  1     6101    6102   6175  global, private-sync-1 (priority 1)",
		"trader        generated  2     6201    6202   6275  global, private-sync-1",
		"global          upstream   -     -                         -                        sv, app-provider, provider, trader",
		"private-sync-1  generated  1     private-sync-1-sequencer  private-sync-1-mediator  provider, trader",
		"alice  provider   100      global, private-sync-1",
		"bob    provider   -        global, private-sync-1",
		"alice-user  provider   alice          CanReadAsAnyParty, alice: CanActAs",
		"viewer      provider   -              -",
		"settle   dar      settle.dar  settle.dar                    provider, trader",
		"app      project  app         my-app-1.2.0.dar (not built)  app-provider, provider, trader",
		"empty    project  empty       -                             app-provider, provider, trader",
		"settle   private-sync-1  provider, trader",
		"Databases: devkit-mediator-private-sync-1, devkit-sequencer-private-sync-1, participant-provider, participant-trader, validator-provider, validator-trader",
		"Not compared: no instance named dvp-lab is registered.",
	)
	hasLines(t, out, "Memory: Docker needs at least 9.3 GB, 13.3 GB recommended.")
}

func TestTopologyPlan_ComparesWithTheRegisteredInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(registry.NewState("lab", "0.10.2")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	same := writeTopology(t, dir, "version: 1\nname: lab\nspliceVersion: 0.10.2\nvalidators: [{name: app-provider}, {name: app-user}]\n")
	code, out, _ := runCLI(t, "localnet", "topology", "plan", same)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	hasLines(t, out, "lab · Splice 0.10.2 · upstream roles: sv on, app-provider on, app-user on", "The plan matches the built-in LocalNet.", "Compared with built-in profile; no saved instance plan.", "No changes against instance lab.")
	grown := filepath.Join(dir, "grown.yaml")
	if err := os.WriteFile(grown, []byte("version: 1\nspliceVersion: 0.10.2\nvalidators: [{name: app-provider}, {name: app-user}, {name: trader}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, _ = runCLI(t, "localnet", "topology", "plan", "--name", "lab", grown)
	hasLines(t, out, "Changes against instance lab (restart):", "restart  validators.trader  adds validator trader")
	_, out, _ = runCLI(t, "localnet", "topology", "plan", grown)
	hasLines(t, out, "unnamed LocalNet · Splice 0.10.2 · upstream roles: sv on, app-provider on, app-user on", "Not compared with an instance: set name in the file or pass --name.")
}

func TestTopologyPlan_JSONMatchesTheAPIReport(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	dir := planDir(t)
	path := writeTopology(t, dir, planFixture)
	code, out, _ := runCLI(t, "localnet", "topology", "plan", "--format", "json", "--name", "other", path)
	var got types.TopologyPlanResponse
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	data, _ := os.ReadFile(path)
	want := localnet.TopologyPlanReport(data, "other", []string{dir}, topology.CurrentProject())
	if code != 0 || got.Plan == nil || got.Plan.Instance != "other" || got.Plan.Digest != want.Plan.Digest {
		t.Errorf("exit %d, report %+v", code, got)
	}
}

func TestTopologyPlan_ReportsIssuesAndFailsOnErrors(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	dir := t.TempDir()
	warned := writeTopology(t, dir, "version: 1\nspliceVersion: 0.10.1\n")
	code, out, _ := runCLI(t, "localnet", "topology", "plan", warned)
	if lines := planLines(out); code != 0 || !strings.HasSuffix(lines[0], "warning: spliceVersion: 0.10.1 is selectable but not a qualification target (targets: 0.10.2, 0.10.3, 0.10.4; qualified: 0.10.2, 0.10.3, 0.10.4)") || lines[1] != "" || !strings.HasPrefix(lines[2], "unnamed LocalNet · Splice 0.10.1") {
		t.Errorf("warned: exit %d\n%s", code, out)
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(invalid, []byte("version: 1\nspliceVersion: 0.10.2\nvalidators: [{name: a}, {name: a}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runCLI(t, "localnet", "topology", "plan", invalid); code != 1 || strings.Contains(out, "Splice") {
		t.Errorf("invalid: exit %d\n%s", code, out)
	}
	if err := os.MkdirAll(filepath.Join(dir, "gap"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gap", "multi-package.yaml"), []byte("packages: [./missing]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(broken, []byte("version: 1\nspliceVersion: 0.10.2\npackages: [{project: gap}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runCLI(t, "localnet", "topology", "plan", broken); code != 1 || !strings.Contains(out, "which has no daml.yaml") || !strings.Contains(out, "Memory:") {
		t.Errorf("broken: exit %d\n%s", code, out)
	}
}

func TestTopologyPlan_ShowsPathsOutsideTheFileDirectoryInFull(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	dar := filepath.Join(t.TempDir(), "lib.dar")
	if err := os.WriteFile(dar, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := writeTopology(t, t.TempDir(), "version: 1\nspliceVersion: 0.10.2\npackages: [{dar: "+dar+"}]\n")
	if code, out, _ := runCLI(t, "localnet", "topology", "plan", path); code != 0 || !strings.Contains(out, "dar     "+dar+"  lib.dar") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestTopologyPlan_UserErrors(t *testing.T) {
	path := writeTopology(t, t.TempDir(), "version: 1\n")
	for _, args := range [][]string{
		{"localnet", "topology", "plan", filepath.Join(t.TempDir(), "missing.yaml")},
		{"localnet", "topology", "plan", "--format", "yaml", path},
		{"localnet", "topology", "plan", "--name", "Bad Name", path},
		{"localnet", "topology", "plan"},
	} {
		if code, _, _ := runCLI(t, args...); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
	}
}
