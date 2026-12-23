package localnetconfig

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const savedLab = "version: 1\nname: lab\nspliceVersion: 0.10.2\nvalidators: [{name: app-provider}, {name: trader}]\n"

var savedLabProject = DamlProject{Dir: "/lab/app", Default: true}

func planOfYAML(t *testing.T, yaml string) []byte {
	t.Helper()
	f, _ := Parse([]byte(yaml))
	f.UseProject(savedLabProject)
	plan, issues := NewPlan(f, PlanInput{Instance: "lab"})
	if HasErrors(issues) {
		t.Fatal(issues)
	}
	data, err := EncodeSavedPlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fileInstance(t *testing.T, yaml string) *registry.State {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	s := registry.NewState("lab", "0.10.2")
	s.DataDir = t.TempDir()
	s.Topology = &registry.Topology{Profile: registry.TopologyProfileCustom, Digest: "sha256:lab", Applied: "sha256:lab", Source: "/lab/localnet.yaml", Dirs: []string{"/lab"}, DamlProject: savedLabProject.Dir, DamlProjectDefault: savedLabProject.Default}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.DataDir, DirName, InputFile), yaml)
	writeFile(t, filepath.Join(s.DataDir, DirName, PlanFile), string(planOfYAML(t, yaml)))
	return s
}

func TestSavedInputReadsTheCopyOfTheInstance(t *testing.T) {
	s := fileInstance(t, savedLab)
	in, err := SavedInput(s)
	if err != nil {
		t.Fatal(err)
	}
	if string(in.YAML) != savedLab || in.Source != "/lab/localnet.yaml" || !slices.Equal(in.Dirs, []string{"/lab"}) || in.Project != savedLabProject {
		t.Errorf("saved input = %+v", in)
	}
	if err := os.Remove(filepath.Join(s.DataDir, DirName, InputFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := SavedInput(s); err == nil || !strings.Contains(err.Error(), "pass the file again with --file") {
		t.Errorf("without the copy: %v", err)
	}
	for what, s := range map[string]*registry.State{"no record": nil, "no topology": {Name: "lab"}, "built-in": {Name: "lab", Topology: &registry.Topology{}}} {
		if in, err := SavedInput(s); in != nil || err != nil {
			t.Errorf("%s: %+v, %v", what, in, err)
		}
	}
}

func TestRunsHereOnlyWithASavedRemoteBlock(t *testing.T) {
	if RunsHere(nil) || RunsHere(fileInstance(t, savedLab)) {
		t.Error("an instance without a remote block counts as one that ignored it")
	}
	if !RunsHere(fileInstance(t, "version: 1\nremote: {host: vps.example.com, user: ops}\n")) {
		t.Error("an instance started with --ignore-remote is not recognised")
	}
}

func TestInstanceBaselinePrefersTheSavedPlan(t *testing.T) {
	s := fileInstance(t, savedLab)
	base, err := InstanceBaseline("lab")
	if err != nil {
		t.Fatal(err)
	}
	if base.Plan == nil || base.Basis != BasisSaved || base.SpliceVersion != "0.10.2" || base.Project != savedLabProject || base.RunsHere {
		t.Fatalf("baseline = %+v", base)
	}
	r := PlanReport([]byte(savedLab), PlanOptions{Baseline: InstanceBaseline})
	if r.Changes == nil || r.Changes.Basis != BasisSaved || r.Changes.Class != ChangeNone {
		t.Errorf("the saved file changes the instance: %+v", r.Changes)
	}

	plan := filepath.Join(s.DataDir, DirName, PlanFile)
	writeFile(t, plan, `{"schema_version":2,"plan":{}}`)
	for _, want := range []string{plan, "schema version 2", "use the DevKit version that saved it", "localnet remove lab"} {
		if _, err := InstanceBaseline("lab"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("newer plan: %v, want %q", err, want)
		}
	}
	writeFile(t, plan, "")
	if _, err := InstanceBaseline("lab"); err == nil || !strings.Contains(err.Error(), plan) || !strings.Contains(err.Error(), "localnet remove lab") {
		t.Errorf("damaged plan: %v", err)
	}
	if err := os.Remove(plan); err != nil {
		t.Fatal(err)
	}
	if _, err := InstanceBaseline("lab"); !errors.Is(err, ErrLostBaseline) || !strings.Contains(err.Error(), "localnet remove lab") {
		t.Errorf("lost plan: %v", err)
	}

	s.Topology.Applied = ""
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if base, err := InstanceBaseline("lab"); err != nil || base.Plan != nil {
		t.Errorf("an interrupted first up has a baseline: %+v, %v", base, err)
	}
}

func TestParseSavedPlanRejectsOtherContent(t *testing.T) {
	for _, data := range []string{"{", `{"schema_version":1}`, `{"plan":{}}`} {
		if _, err := ParseSavedPlan([]byte(data)); err == nil || !strings.Contains(err.Error(), PlanFile) {
			t.Errorf("%s: %v", data, err)
		}
	}
}
