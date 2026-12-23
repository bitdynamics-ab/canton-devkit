package localnetconfig

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const savedLab = "version: 1\nname: lab\nspliceVersion: 0.10.2\nvalidators: [{name: app-provider}, {name: trader}]\n"

func planOfYAML(t *testing.T, yaml string, project DamlProject) []byte {
	t.Helper()
	f, _ := Parse([]byte(yaml))
	f.UseProject(project)
	plan, issues := NewPlan(f, PlanInput{Instance: "lab"})
	if HasErrors(issues) {
		t.Fatal(issues)
	}
	data, err := EncodeSavedPlan(plan, nil, nil)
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
	s.DataDir = registry.DataDirFor("lab")
	project := DamlProject{Dir: filepath.Join(t.TempDir(), "app"), Default: true}
	writeFile(t, filepath.Join(project.Dir, damlProjectFile), "name: app\nversion: 1.0.0\n")
	s.Topology = &registry.Topology{Profile: registry.TopologyProfileCustom, Digest: "sha256:lab", Applied: "sha256:lab", Source: "/lab/localnet.yaml", Dirs: []string{"/lab"}, DamlProject: project.Dir, DamlProjectDefault: project.Default}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.DataDir, DirName, InputFile), yaml)
	writeFile(t, filepath.Join(s.DataDir, DirName, PlanFile), string(planOfYAML(t, yaml, project)))
	return s
}

func TestSavedInputReadsTheCopyOfTheInstance(t *testing.T) {
	s := fileInstance(t, savedLab)
	in, err := SavedInput(s)
	if err != nil {
		t.Fatal(err)
	}
	if string(in.YAML) != savedLab || in.Source != "/lab/localnet.yaml" || !slices.Equal(in.Dirs, []string{"/lab"}) || in.Project != (DamlProject{Dir: s.Topology.DamlProject, Default: true}) {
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

func TestPlanReportSaysThatAnUnfinishedRemovalDeletesTheLedger(t *testing.T) {
	s := fileInstance(t, savedLab)
	s.RemovalPending = true
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	r := PlanReport([]byte("version: 1\nname: lab\nvalidators: [{name: app-provider}]\n"), PlanOptions{Baseline: InstanceBaseline})
	if !r.Valid || r.Changes != nil || r.Plan == nil || r.Plan.SpliceVersion != "0.10.2" || len(r.Issues) != 1 || r.Issues[0].Code != CodeInstance {
		t.Fatalf("report = %+v", r)
	}
	if want := "the last `localnet up lab --recreate` did not finish; the next up finishes it, which deletes the ledger data"; !strings.HasSuffix(r.Issues[0].Message, want) {
		t.Errorf("message %q, want %q", r.Issues[0].Message, want)
	}
}

func TestInstanceBaselinePrefersTheSavedPlan(t *testing.T) {
	s := fileInstance(t, savedLab)
	base, err := InstanceBaseline("lab")
	if err != nil {
		t.Fatal(err)
	}
	if base.Plan == nil || base.Basis != BasisSaved || base.SpliceVersion != "0.10.2" || base.Project != (DamlProject{Dir: s.Topology.DamlProject, Default: true}) || base.RunsHere {
		t.Fatalf("baseline = %+v", base)
	}
	r := PlanReport([]byte(savedLab), PlanOptions{Baseline: InstanceBaseline})
	if r.Changes == nil || r.Changes.Basis != BasisSaved || r.Changes.Class != ChangeNone {
		t.Errorf("the saved file changes the instance: %+v", r.Changes)
	}

	plan := filepath.Join(s.DataDir, DirName, PlanFile)
	writeFile(t, plan, `{"schema_version":2,"plan":{}}`)
	for _, want := range []string{plan, "schema version 2", "use the DevKit version that saved it", "localnet up lab --recreate"} {
		if _, err := InstanceBaseline("lab"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("newer plan: %v, want %q", err, want)
		}
	}
	writeFile(t, plan, "")
	if _, err := InstanceBaseline("lab"); err == nil || !strings.Contains(err.Error(), plan) || !strings.Contains(err.Error(), "localnet up lab --recreate") {
		t.Errorf("damaged plan: %v", err)
	}
	if err := os.Remove(plan); err != nil {
		t.Fatal(err)
	}
	if _, err := InstanceBaseline("lab"); !errors.Is(err, ErrLostBaseline) || !strings.Contains(err.Error(), "localnet up lab --recreate") {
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

func TestUnapplied(t *testing.T) {
	for _, tc := range []struct {
		name  string
		topo  *registry.Topology
		wants bool
	}{
		{"no config", nil, false},
		{"no up finished", &registry.Topology{Digest: "sha256:a"}, true},
		{"the last up finished", &registry.Topology{Digest: "sha256:a", Applied: "sha256:a"}, false},
		{"the last up did not finish", &registry.Topology{Digest: "sha256:a", Applied: "sha256:a", ApplyPending: true}, true},
	} {
		if got := Unapplied(&registry.State{Topology: tc.topo}); got != tc.wants {
			t.Errorf("%s: Unapplied = %v, want %v", tc.name, got, tc.wants)
		}
	}
}

func TestDeclaredPlanNeedsAFileAndAFinishedUp(t *testing.T) {
	s := fileInstance(t, savedLab)
	if plan, err := DeclaredPlan(s); err != nil || len(plan.Nodes) != 3 {
		t.Errorf("plan %+v, %v", plan, err)
	}
	if err := os.Remove(filepath.Join(s.DataDir, DirName, PlanFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := DeclaredPlan(s); !errors.Is(err, ErrLostBaseline) {
		t.Errorf("lost plan: %v", err)
	}
	s.Topology.Applied = ""
	if _, err := DeclaredPlan(s); !errors.Is(err, ErrNotApplied) {
		t.Errorf("before the first up finished: %v", err)
	}
	if _, err := DeclaredPlan(&registry.State{Name: "plain"}); !errors.Is(err, ErrNotFromFile) {
		t.Errorf("a plain instance: %v", err)
	}
}

func TestLastVerifyReadsTheSavedReport(t *testing.T) {
	s := fileInstance(t, savedLab)
	if r, err := LastVerify(s); r != nil || err != nil {
		t.Errorf("before the first verify: %+v, %v", r, err)
	}
	path := filepath.Join(s.DataDir, DirName, VerifyFile)
	writeFile(t, path, `{"schema_version":1,"overall":"unhealthy"}`)
	if r, err := LastVerify(s); err != nil || r.Overall != "unhealthy" {
		t.Errorf("saved report: %+v, %v", r, err)
	}
	writeFile(t, path, "{")
	if _, err := LastVerify(s); err == nil || !strings.Contains(err.Error(), VerifyFile) {
		t.Errorf("damaged report: %v", err)
	}
}

func TestEncodeUnfinishedKeepsTheAppliedPlan(t *testing.T) {
	s := fileInstance(t, savedLab)
	applied, err := SavedPlan(s)
	if err != nil {
		t.Fatal(err)
	}
	same, grown := *applied, *applied
	grown.Digest = "sha256:grown"
	for _, plan := range []*types.LocalNetConfigPlan{&grown, &grown, &same} {
		data, err := EncodeUnfinished(s, plan)
		if err != nil {
			t.Fatal(err)
		}
		if data != nil {
			writeFile(t, planPath(s), string(data))
		}
	}
	unfinished, err := UnfinishedPlans(s)
	if err != nil || len(unfinished) != 1 || unfinished[0].Digest != grown.Digest {
		t.Errorf("unfinished plans %+v, %v; want the new one once", unfinished, err)
	}
	if saved, err := SavedPlan(s); err != nil || saved.Digest != applied.Digest {
		t.Errorf("applied plan %+v, %v", saved, err)
	}
	if base, err := InstanceBaseline("lab"); err != nil || len(base.Unfinished) != 1 {
		t.Errorf("baseline %+v, %v", base, err)
	}

	if err := os.Remove(planPath(s)); err != nil {
		t.Fatal(err)
	}
	s.Topology.Applied = ""
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	data, err := EncodeUnfinished(s, &grown)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, planPath(s), string(data))
	if base, err := InstanceBaseline("lab"); err != nil || base.Plan != nil || len(base.Unfinished) != 1 || base.Unfinished[0].Digest != grown.Digest {
		t.Errorf("baseline of a first up that did not finish %+v, %v", base, err)
	}
	if packages, err := ProvisionedPackages(s); len(packages) != 0 || err != nil {
		t.Errorf("provisioned packages %+v, %v", packages, err)
	}
	if plan, err := ParseSavedPlan(data); plan != nil || err == nil {
		t.Errorf("a snapshot takes the plan of an up that did not finish: %+v, %v", plan, err)
	}
	if data, err := EncodeUnfinished(s, &grown); data != nil || err != nil {
		t.Errorf("the same plan again: %s, %v", data, err)
	}
	if data, err := EncodeUnfinished(registry.NewState("plain", "0.10.2"), &grown); data != nil || err != nil {
		t.Errorf("an instance without a LocalNet config: %s, %v", data, err)
	}
}
