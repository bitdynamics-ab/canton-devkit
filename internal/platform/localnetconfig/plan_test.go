package localnetconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func planOK(t *testing.T, src string, in PlanInput) *types.LocalNetConfigPlan {
	t.Helper()
	f := parseOK(t, src)
	if issues := Validate(f, ValidateEnv{Dirs: in.Dirs}); HasErrors(issues) {
		t.Fatalf("invalid fixture: %v", issueLines(issues))
	}
	plan, issues := NewPlan(f, in)
	if len(issues) != 0 {
		t.Fatalf("plan issues: %v", issueLines(issues))
	}
	return plan
}

const dvpLab = `version: 1
name: dvp-lab
spliceVersion: 0.10.2
basePort: 6000
dedicatedSynchronizers:
  private-sync-1: {}
validators:
  - name: provider
    synchronizers: [{name: private-sync-1, priority: 10}]
    parties: [{hint: alice, amulets: 100}]
    users: [{id: ops, primaryParty: alice, rights: [CanReadAsAnyParty], parties: [{hint: alice}]}]
  - name: trader
    synchronizers: [{name: private-sync-1}]
packages:
  - dar: settle.dar
    vet: {private-sync-1: [provider]}
`

func TestPlanForGeneratedValidators(t *testing.T) {
	plan := planOK(t, dvpLab, PlanInput{})
	if plan.Instance != "dvp-lab" || plan.SpliceVersion != "0.10.2" || plan.BasePort != 6000 || plan.UpstreamEquivalent {
		t.Errorf("header = %+v", plan)
	}
	if got := plan.UpstreamRoles; !reflect.DeepEqual(got, []types.LocalNetConfigUpstreamRole{{Name: "sv", On: true}, {Name: AppProvider}, {Name: AppUser}}) {
		t.Errorf("upstream roles = %+v", got)
	}
	sv, provider, trader := plan.Nodes[0], plan.Nodes[1], plan.Nodes[2]
	if sv.Name != "sv" || sv.Origin != OriginUpstream || sv.Ports.Ledger != 4901 || sv.HostPorts.Ledger != 6011 || sv.HostPorts.JSON != 6015 {
		t.Errorf("sv = %+v", sv)
	}
	if provider.Origin != OriginGenerated || provider.Slot != 1 || provider.Ports != ValidatorPorts(1) || provider.HostPorts.Ledger != 6101 || provider.HostPorts.JSON != 6175 {
		t.Errorf("provider = %+v", provider)
	}
	if trader.Slot != 2 || trader.Ports.Ledger != 20201 || !reflect.DeepEqual(trader.Databases, []string{"participant-trader", "validator-trader"}) {
		t.Errorf("trader = %+v", trader)
	}
	if got := provider.Synchronizers; !reflect.DeepEqual(got, []types.LocalNetConfigConnection{{Synchronizer: "global"}, {Synchronizer: "private-sync-1", Priority: 10}}) {
		t.Errorf("provider connections = %+v", got)
	}
	global, private := plan.Synchronizers[0], plan.Synchronizers[1]
	if global.Origin != OriginUpstream || !reflect.DeepEqual(global.Members, []string{"sv", "provider", "trader"}) {
		t.Errorf("global = %+v", global)
	}
	if private.Slot != 1 || private.Sequencer != "private-sync-1-sequencer" || private.Ports.SequencerPublic != 15108 || !reflect.DeepEqual(private.Members, []string{"provider", "trader"}) {
		t.Errorf("private-sync-1 = %+v", private)
	}
	wantDBs := []string{"devkit-mediator-private-sync-1", "devkit-sequencer-private-sync-1", "participant-provider", "participant-trader", "validator-provider", "validator-trader"}
	if !reflect.DeepEqual(plan.Databases, wantDBs) {
		t.Errorf("databases = %v", plan.Databases)
	}
	if got := plan.Parties; len(got) != 1 || got[0].Amulets != "100" || !reflect.DeepEqual(got[0].Synchronizers, []string{"global", "private-sync-1"}) {
		t.Errorf("parties = %+v", got)
	}
	if got := plan.Users; len(got) != 1 || got[0].PrimaryParty != "alice" || !reflect.DeepEqual(got[0].Parties[0].Rights, []string{"CanActAs"}) {
		t.Errorf("users = %+v", got)
	}
	wantVet := []types.LocalNetConfigVetCell{
		{Package: "settle", Node: "provider", Synchronizer: "global"},
		{Package: "settle", Node: "trader", Synchronizer: "global"},
		{Package: "settle", Node: "provider", Synchronizer: "private-sync-1"},
	}
	if !reflect.DeepEqual(plan.Vetting, wantVet) {
		t.Errorf("vetting = %+v", plan.Vetting)
	}
	if pkg := plan.Packages[0]; pkg.Source != PackageSourceDAR || pkg.Path != "settle.dar" || pkg.DARs[0].Exists {
		t.Errorf("package = %+v", pkg)
	}
	if !strings.HasPrefix(plan.Digest, "sha256:") || plan.Digest != PlanDigest(plan) {
		t.Errorf("digest = %q", plan.Digest)
	}
}

func TestPlanBuiltinsAreUpstreamEquivalent(t *testing.T) {
	for _, name := range Builtins() {
		f, _ := Builtin(name)
		plan, issues := NewPlan(f, PlanInput{Instance: "demo"})
		if len(issues) != 0 || !plan.UpstreamEquivalent || plan.SpliceVersion != "0.10.2" || len(plan.Databases) != 0 {
			t.Errorf("%s: %+v %v", name, plan, issues)
		}
		if plan.Nodes[1].HostPorts != (types.LocalNetConfigNodePorts{}) || plan.Nodes[1].Ports.Ledger != 3901 {
			t.Errorf("%s: app-provider = %+v", name, plan.Nodes[1])
		}
	}
	multi, _ := Builtin("multi-sync")
	plan, _ := NewPlan(multi, PlanInput{})
	if app := plan.Synchronizers[1]; app.Origin != OriginUpstream || app.Sequencer != "app-sequencer" || app.Ports != nil {
		t.Errorf("app-synchronizer = %+v", app)
	}
}

func TestPlanUpstreamEquivalence(t *testing.T) {
	for src, want := range map[string]bool{
		"version: 1\nvalidators: [{name: app-user}, {name: app-provider}]\n":                                            true,
		"version: 1\nbasePort: 7000\n":                                                                                  true,
		"version: 1\nvalidators: [{name: app-provider}]\n":                                                              false,
		"version: 1\nvalidators: 1\n":                                                                                   false,
		"version: 1\ndedicatedSynchronizers: {s1: {}}\nvalidators: [{name: app-provider}, {name: app-user}]\n":          false,
		"version: 1\ndedicatedSynchronizers: {app-synchronizer: {}}\nsv: {synchronizers: [{name: app-synchronizer}]}\n": false,
		"version: 1\ndedicatedSynchronizers: {app-synchronizer: {}}\nvalidators: [{name: app-provider, synchronizers: [{name: app-synchronizer}]}, {name: app-user}]\n":                                                         false,
		"version: 1\ndedicatedSynchronizers: {app-synchronizer: {}}\nvalidators: [{name: app-provider, synchronizers: [{name: app-synchronizer, priority: 5}]}, {name: app-user, synchronizers: [{name: app-synchronizer}]}]\n": false,
	} {
		if got := planOK(t, src, PlanInput{}).UpstreamEquivalent; got != want {
			t.Errorf("%q: upstream equivalent = %v, want %v", src, got, want)
		}
	}
}

func TestPlanResetsARaisedPriorityItself(t *testing.T) {
	const layout = "version: 1\ndedicatedSynchronizers: {app-synchronizer: {}}\nvalidators: [{name: app-provider, synchronizers: [{name: app-synchronizer%s}]}, {name: app-user, synchronizers: [{name: app-synchronizer}]}]\n"
	raised := planOK(t, strings.Replace(layout, "%s", ", priority: 10", 1), PlanInput{})
	back := planOK(t, strings.Replace(layout, "%s", "", 1), PlanInput{Prior: raised})
	if back.UpstreamEquivalent {
		t.Error("a plan that lowers a priority to 0 is upstream equivalent, so nothing resets the priority")
	}
	if again := planOK(t, strings.Replace(layout, "%s", "", 1), PlanInput{Prior: back}); !again.UpstreamEquivalent {
		t.Error("a plan after the reset is not upstream equivalent")
	}
}

func TestPlanResetsAPriorityThatAnUnfinishedUpRaised(t *testing.T) {
	const layout = "version: 1\ndedicatedSynchronizers: {app-synchronizer: {}}\nvalidators: [{name: app-provider, synchronizers: [{name: app-synchronizer%s}]}, {name: app-user, synchronizers: [{name: app-synchronizer}]}]\n"
	applied := planOK(t, strings.Replace(layout, "%s", "", 1), PlanInput{})
	raised := planOK(t, strings.Replace(layout, "%s", ", priority: 5", 1), PlanInput{Prior: applied})
	back := planOK(t, strings.Replace(layout, "%s", "", 1), PlanInput{Prior: applied, Unfinished: []*types.LocalNetConfigPlan{raised}})
	if !applied.UpstreamEquivalent || back.UpstreamEquivalent {
		t.Errorf("upstream equivalent before %v and after %v, so nothing resets the priority", applied.UpstreamEquivalent, back.UpstreamEquivalent)
	}
	if again := planOK(t, strings.Replace(layout, "%s", "", 1), PlanInput{Prior: applied, Unfinished: []*types.LocalNetConfigPlan{raised, back}}); again.Digest != back.Digest {
		t.Error("the retry of the reset is another plan")
	}
}

func TestPlanKeepsTheSlotsOfAnUnfinishedUp(t *testing.T) {
	applied := planOK(t, "version: 1\ndedicatedSynchronizers: {a: {}}\nvalidators: [{name: x}]\n", PlanInput{})
	tried := planOK(t, "version: 1\ndedicatedSynchronizers: {a: {}, b: {}}\nvalidators: [{name: x}, {name: y}]\n", PlanInput{Prior: applied})
	next := planOK(t, "version: 1\ndedicatedSynchronizers: {c: {}, b: {}, a: {}}\nvalidators: [{name: z}, {name: y}, {name: x}]\n", PlanInput{Prior: applied, Unfinished: []*types.LocalNetConfigPlan{tried}})
	slots := map[string]int{}
	for _, n := range next.Nodes {
		slots[n.Name] = n.Slot
	}
	for _, s := range next.Synchronizers {
		slots["sync/"+s.Name] = s.Slot
	}
	want := map[string]int{"sv": 0, "x": 1, "y": 2, "z": 3, "sync/global": 0, "sync/a": 1, "sync/b": 2, "sync/c": 3}
	if !reflect.DeepEqual(slots, want) {
		t.Errorf("slots = %v, want %v", slots, want)
	}
}

func TestPlanKeepsPriorSlots(t *testing.T) {
	first := planOK(t, "version: 1\ndedicatedSynchronizers: {a: {}, b: {}}\nvalidators: [{name: x}, {name: y}]\n", PlanInput{})
	next := planOK(t, "version: 1\ndedicatedSynchronizers: {c: {}, b: {}}\nvalidators: [{name: z}, {name: y}, {name: x}]\n", PlanInput{Prior: first})
	slots := map[string]int{}
	for _, n := range next.Nodes {
		slots[n.Name] = n.Slot
	}
	for _, s := range next.Synchronizers {
		slots["sync/"+s.Name] = s.Slot
	}
	want := map[string]int{"sv": 0, "x": 1, "y": 2, "z": 3, "sync/global": 0, "sync/b": 2, "sync/c": 1}
	if !reflect.DeepEqual(slots, want) {
		t.Errorf("slots = %v, want %v", slots, want)
	}
}

func TestAssignSlotsIgnoresClashingPriorSlots(t *testing.T) {
	got := assignSlots([]string{"a", "b", "c"}, map[string]int{"a": 2, "b": 2, "c": 0})
	if !reflect.DeepEqual(got, map[string]int{"a": 2, "b": 1, "c": 3}) {
		t.Errorf("slots = %v", got)
	}
}

func TestPlanRejectsRetainedSlotsThatOverflowThePortRange(t *testing.T) {
	for _, tc := range []struct {
		name  string
		src   string
		prior types.LocalNetConfigPlan
		want  string
	}{
		{"container", "version: 1\nvalidators: [{name: trader}]\n",
			types.LocalNetConfigPlan{Nodes: []types.LocalNetConfigNode{{Name: "trader", Slot: 460}}},
			"error 2:14: validators[0]: container port 66000 for trader is above 65535"},
		{"host", "version: 1\nbasePort: 60000\nvalidators: [{name: trader}]\n",
			types.LocalNetConfigPlan{Nodes: []types.LocalNetConfigNode{{Name: "trader", Slot: 60}}},
			"error 3:14: validators[0]: host port 66001 for trader is above 65535"},
		{"synchronizer", "version: 1\ndedicatedSynchronizers: {s1: {}}\n",
			types.LocalNetConfigPlan{Synchronizers: []types.LocalNetConfigSynchronizer{{Name: "s1", Slot: 506}}},
			"error 2:26: dedicatedSynchronizers.s1: container port 65607 for s1 is above 65535"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, issues := NewPlan(parseOK(t, tc.src), PlanInput{Prior: &tc.prior})
			got := issueLines(issues)
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("issues = %v, want %q", got, tc.want)
			}
		})
	}
	edge := planOK(t, "version: 1\nbasePort: 60000\nvalidators: [{name: trader}]\n", PlanInput{Prior: &types.LocalNetConfigPlan{Nodes: []types.LocalNetConfigNode{{Name: "trader", Slot: 54}}}})
	if edge.Nodes[1].HostPorts.JSON != 65475 {
		t.Errorf("slot 54 host ports = %+v", edge.Nodes[1].HostPorts)
	}
}

func TestCheckPortsRejectsPortsTwoNodesShare(t *testing.T) {
	p := &planner{
		f: &File{Validators: Validators{List: []Validator{{Name: "a"}, {Name: "b"}}}},
		plan: &types.LocalNetConfigPlan{
			Nodes: []types.LocalNetConfigNode{
				{Name: "a", Ports: ValidatorPorts(1), HostPorts: ValidatorHostPorts(6000, 1)},
				{Name: "b", Ports: ValidatorPorts(2), HostPorts: ValidatorHostPorts(6000, 1)},
			},
			Synchronizers: []types.LocalNetConfigSynchronizer{{Name: "s1", Ports: &types.LocalNetConfigSyncPorts{MediatorAdmin: 20201}}},
		},
	}
	p.checkPorts()
	want := []string{
		"error validators[1]: host port 6101 for b is already used by a",
		"error dedicatedSynchronizers.s1: container port 20201 for s1 is already used by b",
	}
	if got := issueLines(p.sorted()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("issues:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestPortsFollowTheBlocks(t *testing.T) {
	if got := ValidatorPorts(3); got != (types.LocalNetConfigNodePorts{HTTPHealth: 20300, Ledger: 20301, Admin: 20302, ValidatorAdmin: 20303, GRPCHealth: 20361, JSON: 20375}) {
		t.Errorf("validator ports = %+v", got)
	}
	if got := ValidatorHostPorts(0, 3); got != (types.LocalNetConfigNodePorts{}) {
		t.Errorf("host ports without basePort = %+v", got)
	}
	if got := ValidatorHostPorts(60000, MaxValidators); got.JSON != 61075 {
		t.Errorf("highest host port = %d", got.JSON)
	}
	if got := UpstreamHostPorts(5000, AppUser); got != (types.LocalNetConfigNodePorts{Ledger: 5031, Admin: 5032, JSON: 5035}) {
		t.Errorf("app-user host ports = %+v", got)
	}
	if got := SyncPortsFor(MaxDedicatedSynchronizers); got != (types.LocalNetConfigSyncPorts{MediatorAdmin: 15407, SequencerPublic: 15408, SequencerAdmin: 15409, BFTPeer: 15410, SequencerHealth: 15462, MediatorHealth: 15463}) {
		t.Errorf("sync ports = %+v", got)
	}
}

func TestDefaultSpliceVersionIsTheNewestCataloguedQualifiedRelease(t *testing.T) {
	if got, ok := newestIn([]string{"0.9.4", "0.10.2", "0.10.3", "0.10.9"}, []string{"0.10.2", "0.10.3", "0.10.4"}); got != "0.10.3" || !ok {
		t.Errorf("newest = %s %v", got, ok)
	}
	if got, ok := newestIn([]string{"0.10.2", "0.10.4"}, nil); got != "" || ok {
		t.Errorf("without a qualified release = %q %v", got, ok)
	}
	if got, ok := DefaultSpliceVersion(); got != "0.10.2" || !ok {
		t.Errorf("DefaultSpliceVersion = %s %v", got, ok)
	}
}

func TestShippedVersionsAreCataloguedOnASupportedLineWithMemoryValues(t *testing.T) {
	fallback := splice.MinMemoryFor(splice.Version{})
	for _, tag := range qualificationTargets {
		v, err := splice.Resolve(tag)
		if err != nil || !slices.Contains(supportedLines, v.Major) || splice.MinMemoryFor(v) <= fallback {
			t.Errorf("%s: line %q, minimum memory %d, %v", tag, v.Major, splice.MinMemoryFor(v), err)
		}
	}
	for _, tag := range shippedQualifiedVersions {
		if !slices.Contains(qualificationTargets, tag) {
			t.Errorf("%s is qualified but not a target", tag)
		}
	}
	if _, ok := newestIn(splice.Supported(), shippedQualifiedVersions); !ok {
		t.Error("a file without spliceVersion has no default")
	}
}

func TestNoDefaultSpliceVersionBeforeAReleaseQualifies(t *testing.T) {
	withQualified(t)
	if got, ok := DefaultSpliceVersion(); got != "" || ok {
		t.Errorf("DefaultSpliceVersion = %q %v", got, ok)
	}
	plan := planOK(t, "version: 1\nspliceVersion: 0.10.4\n", PlanInput{})
	if plan.SpliceVersion != "0.10.4" {
		t.Errorf("explicit version = %s", plan.SpliceVersion)
	}
	f := parseOK(t, "version: 1\n")
	if plan, _ := NewPlan(f, PlanInput{}); plan.SpliceVersion != "" {
		t.Errorf("plan picked %s with nothing qualified", plan.SpliceVersion)
	}
}

func TestMemoryScalesWithTheTopology(t *testing.T) {
	plan := planOK(t, dvpLab, PlanInput{})
	m := plan.Memory
	if EstimateMemory(plan) != m {
		t.Errorf("EstimateMemory = %+v, plan.Memory = %+v", EstimateMemory(plan), m)
	}
	if m.GeneratedValidators != 2 || m.DedicatedSynchronizers != 1 || m.UpstreamRolesOff != 2 || m.BaseMinBytes != 8_000_000_000 || m.BaseRecommendedBytes != 12_000_000_000 {
		t.Errorf("memory inputs = %+v", m)
	}
	if m.MinBytes != 8_000_000_000+1_400_000_000+500_000_000-1_300_000_000 || m.RecommendedBytes != m.BaseRecommendedBytes+600_000_000 {
		t.Errorf("memory = %+v", m)
	}
	plan.SpliceVersion = "0.11.0"
	if got := EstimateMemory(plan); got != m {
		t.Errorf("0.11.0 memory = %+v, 0.10.2 memory = %+v", got, m)
	}
	uncatalogued := planOK(t, "version: 1\nspliceVersion: 0.10.9\nvalidators: 1\n", PlanInput{})
	if uncatalogued.Memory.BaseMinBytes != splice.MinMemoryFor(splice.Version{Major: "0.10"}) {
		t.Errorf("uncatalogued 0.10 memory = %+v", uncatalogued.Memory)
	}
	if v := catalogueVersion("nightly"); v.Major != "" || v.Tag != "nightly" {
		t.Errorf("catalogueVersion(nightly) = %+v", v)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPlanDiscoversProjectDARs(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "app", "daml.yaml"), "name: my-app\nversion: 1.2.0\n")
	writeFile(t, filepath.Join(dir, "app", ".daml", "dist", "my-app-1.2.0.dar"), "")
	writeFile(t, filepath.Join(dir, "deps", "token.dar"), "")
	writeFile(t, filepath.Join(dir, "mono", "multi-package.yaml"), "packages:\n- ./iface\n- ./main\n")
	writeFile(t, filepath.Join(dir, "mono", "iface", "daml.yaml"), "name: .\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(dir, "mono", "main", "daml.yaml"), "name: mono-main\nversion: 1.0.0\n")
	src := "version: 1\npackages:\n  - project: app\n  - dar: deps/token.dar\n  - name: mono\n    project: mono\n"
	plan := planOK(t, src, PlanInput{Dirs: []string{dir}})
	app, token, mono := plan.Packages[0], plan.Packages[1], plan.Packages[2]
	if app.Name != "my-app" || app.Source != PackageSourceDaml || len(app.DARs) != 1 || app.DARs[0].Name != "my-app" || app.DARs[0].Version != "1.2.0" || !app.DARs[0].Exists {
		t.Errorf("app = %+v", app)
	}
	if token.Path != filepath.Join(dir, "deps", "token.dar") || !token.DARs[0].Exists {
		t.Errorf("token = %+v", token)
	}
	if len(mono.DARs) != 2 || mono.DARs[0].Name != "iface" || mono.DARs[0].Exists || mono.DARs[1].Path != filepath.Join(dir, "mono", "main", ".daml", "dist", "mono-main-1.0.0.dar") {
		t.Errorf("mono = %+v", mono)
	}
	abs := planOK(t, "version: 1\npackages: [{dar: "+filepath.Join(dir, "deps", "token.dar")+"}]\n", PlanInput{Dirs: []string{t.TempDir()}})
	if !abs.Packages[0].DARs[0].Exists {
		t.Errorf("absolute dar = %+v", abs.Packages[0])
	}
	absProject := planOK(t, "version: 1\npackages: [{project: '"+filepath.Join(dir, "app")+"'}]\n", PlanInput{})
	if dars := absProject.Packages[0].DARs; len(dars) != 1 || dars[0].Name != "my-app" {
		t.Errorf("absolute project without directories = %+v", absProject.Packages[0])
	}
	noDirs := planOK(t, "version: 1\npackages: [{project: app}]\n", PlanInput{})
	if len(noDirs.Packages[0].DARs) != 0 {
		t.Errorf("discovery ran for a relative path without directories: %+v", noDirs.Packages[0])
	}
}

func TestPlanReportsBrokenProjects(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "bad", "daml.yaml"), "name: [\n")
	writeFile(t, filepath.Join(dir, "gap", "multi-package.yaml"), "packages: [./missing]\n")
	writeFile(t, filepath.Join(dir, "broken", "multi-package.yaml"), "packages: {\n")
	writeFile(t, filepath.Join(dir, "nested", "multi-package.yaml"), "packages: [./inner]\n")
	writeFile(t, filepath.Join(dir, "nested", "inner", "daml.yaml"), "name: [\n")
	f := parseOK(t, "version: 1\npackages: [{project: bad}, {project: gap}, {project: broken}, {project: nested}]\n")
	_, issues := NewPlan(f, PlanInput{Dirs: []string{dir}})
	got := issueLines(issues)
	if len(got) != 4 || !strings.Contains(got[0], "packages[0].project") || !strings.Contains(got[1], "lists ./missing, which has no daml.yaml") {
		t.Errorf("issues = %v", got)
	}
	if _, err := DiscoverDARs(t.TempDir()); err == nil {
		t.Error("DiscoverDARs accepted a directory without a project file")
	}
}

func TestImplicitPlanFollowsTheInstanceProfile(t *testing.T) {
	plain := ImplicitPlan(&registry.State{Name: "demo", SpliceVersion: "0.8.1"})
	if plain.Instance != "demo" || plain.SpliceVersion != "0.8.1" || len(plain.Synchronizers) != 1 {
		t.Errorf("plain = %+v", plain)
	}
	multi := ImplicitPlan(&registry.State{Name: "ms", SpliceVersion: "0.10.2", Topology: &registry.Topology{Profile: registry.TopologyProfileMultiSync}})
	if len(multi.Synchronizers) != 2 || multi.Synchronizers[1].Name != AppSynchronizer {
		t.Errorf("multi-sync = %+v", multi.Synchronizers)
	}
}

func TestImplicitYAMLPlansLikeTheImplicitPlan(t *testing.T) {
	for _, s := range []*registry.State{
		{Name: "demo", SpliceVersion: "0.10.2"},
		{Name: "ms", SpliceVersion: "0.10.4", Topology: &registry.Topology{Profile: registry.TopologyProfileMultiSync}},
		{Name: "older", SpliceVersion: "0.9.4"},
		{Name: "newer", SpliceVersion: "0.11.0"},
	} {
		data, err := ImplicitYAML(s)
		if err != nil {
			t.Fatal(err)
		}
		f, issues := Parse(data)
		if f == nil || HasErrors(issues) || f.Name != s.Name || f.SpliceVersion != s.SpliceVersion {
			t.Fatalf("%s: %q parses to %+v, %v", s.Name, data, f, issues)
		}
		f.UseProject(DamlProject{Dir: t.TempDir(), Default: true})
		plan, issues := NewPlan(f, PlanInput{Instance: s.Name})
		if HasErrors(issues) || plan.Digest != ImplicitPlan(s).Digest {
			t.Errorf("%s: exported YAML plans to %s, implicit plan is %s", s.Name, plan.Digest, ImplicitPlan(s).Digest)
		}
	}
}

func TestImplicitYAMLRefusesASpliceVersionThatFilesDoNotSupport(t *testing.T) {
	data, err := ImplicitYAML(&registry.State{Name: "old", SpliceVersion: "0.8.4"})
	if data != nil || !errors.Is(err, ErrNoImplicit) || !strings.Contains(err.Error(), "spliceVersion: 0.8.4 cannot be used with LocalNet config files") {
		t.Errorf("%q, %v", data, err)
	}
}
