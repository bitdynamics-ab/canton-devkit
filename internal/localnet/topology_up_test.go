package localnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology/render"
)

const topologyTag = "0.10.2"

const labTopology = `version: 1
spliceVersion: 0.10.2
validators:
  - name: app-provider
  - name: alpha
  - name: beta
`

type upRecorder struct {
	NopProgress
	started  []Step
	finished map[Step]string
	failed   Step
	summary  string
	cause    string
	warnings []string
	out      strings.Builder
	done     string
}

func (r *upRecorder) Out() io.Writer { return &r.out }

func (r *upRecorder) Done(detail string) { r.done = detail }

func (r *upRecorder) StartStep(s Step, _ string) { r.started = append(r.started, s) }

func (r *upRecorder) FinishStep(s Step, detail string) {
	if r.finished == nil {
		r.finished = map[Step]string{}
	}
	r.finished[s] = detail
}

func (r *upRecorder) FailStep(s Step, summary string, cause error) {
	r.failed, r.summary = s, summary
	if cause != nil {
		r.cause = cause.Error()
	}
}

func (r *upRecorder) Warn(m string) { r.warnings = append(r.warnings, m) }

type topologyUp struct {
	t            *testing.T
	projectDir   string
	composeFiles []string
	stub         *composeRunnerStub
	upErr        error
	prov         *fakeProvisionClients
}

type failingRunner struct {
	*composeRunnerStub
	err error
}

func (f failingRunner) Up(ctx context.Context) error {
	_ = f.composeRunnerStub.Up(ctx)
	return f.err
}

func (f failingRunner) UpExcept(ctx context.Context, excluded ...string) error {
	_ = f.composeRunnerStub.UpExcept(ctx, excluded...)
	return f.err
}

func newTopologyUp(t *testing.T) *topologyUp {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	stubProjectContainers(t)
	prev := composePortCmd
	t.Cleanup(func() { composePortCmd = prev })
	composePortCmd = func(_ context.Context, _, service string, internal int) ([]byte, error) {
		if service != "canton" || internal == 10013 {
			return nil, errors.New("not published")
		}
		return []byte(fmt.Sprintf("127.0.0.1:%d\n", internal+20000)), nil
	}
	return &topologyUp{t: t, projectDir: fakeSpliceProject(t), prov: fakeProvisioning(t)}
}

func (u *topologyUp) run(prog Progress, opts *UpOptions) int {
	u.t.Helper()
	u.stub = &composeRunnerStub{}
	opts.SkipPreflight = true
	opts.FetchFn = func(context.Context, splice.Version, string, io.Writer) (string, error) {
		return u.projectDir, nil
	}
	opts.NewRunner = func(_ string, files, _, _ []string, _ string, _ io.Writer) composeOps {
		u.composeFiles = files
		if u.upErr != nil {
			return failingRunner{u.stub, u.upErr}
		}
		return u.stub
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return RunUp(ctx, prog, opts)
}

func (u *topologyUp) up(name, yaml string) (int, *upRecorder) {
	u.t.Helper()
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: name, Topology: &TopologyInput{YAML: []byte(yaml), Source: "/lab/localnet.yaml"}})
	return code, rec
}

func (u *topologyUp) mustUp(name, yaml string) *registry.State {
	u.t.Helper()
	code, rec := u.up(name, yaml)
	if code != ExitSuccess {
		u.t.Fatalf("RunUp = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	state, err := registry.Read(name)
	if err != nil {
		u.t.Fatal(err)
	}
	return state
}

func savedPlanFor(t *testing.T, name string) *types.TopologyPlan {
	t.Helper()
	plan, err := readSavedPlan(name)
	if err != nil || plan == nil {
		t.Fatalf("saved plan = %v, %v", plan, err)
	}
	return plan
}

func nodeNamed(plan *types.TopologyPlan, name string) types.TopologyNode {
	for _, n := range plan.Nodes {
		if n.Name == name {
			return n
		}
	}
	return types.TopologyNode{}
}

func TestRunUp_TopologyCreatesTheInstanceAndSavesItsFirstBaseline(t *testing.T) {
	u := newTopologyUp(t)
	state := u.mustUp("lab", labTopology)

	dir := TopologyDir("lab")
	if got := u.composeFiles[len(u.composeFiles)-1]; got != filepath.Join(dir, render.ComposeFile) {
		t.Errorf("last compose file = %s, want the topology overlay", got)
	}
	if !slices.Equal(state.ComposeFiles, u.composeFiles) {
		t.Errorf("state compose files = %v, runner saw %v", state.ComposeFiles, u.composeFiles)
	}
	if copied, _ := os.ReadFile(filepath.Join(dir, TopologyInputFile)); string(copied) != labTopology {
		t.Errorf("topology copy = %q", copied)
	}
	plan := savedPlanFor(t, "lab")
	if state.Topology.Digest != plan.Digest || state.Topology.Source != "/lab/localnet.yaml" || state.Topology.Profile != registry.TopologyProfileCustom {
		t.Errorf("registry topology = %+v, saved digest %s", state.Topology, plan.Digest)
	}
	if got := state.Topology.ParticipantNames(); !slices.Equal(got, []string{"sv", "app-provider", "alpha", "beta"}) {
		t.Errorf("participants = %v", got)
	}
	if api := topologyFor(state.Topology); api.Source != "/lab/localnet.yaml" || api.Digest != plan.Digest {
		t.Errorf("API topology = %+v", api)
	}
	if slices.Contains(state.Profiles, "app-user") || !slices.Contains(state.Profiles, "app-provider") {
		t.Errorf("profiles = %v", state.Profiles)
	}
	env, _ := os.ReadFile(filepath.Join(registry.DataDirFor("lab"), "overlay.env"))
	if !strings.Contains(string(env), "APP_USER_PROFILE=off") {
		t.Errorf("overlay env does not switch app-user off:\n%s", env)
	}
	if _, ok := state.Credentials["alpha"]; !ok || len(state.Credentials) != 4 {
		t.Errorf("credentials = %v", state.Credentials)
	}
	alpha := nodeNamed(plan, "alpha")
	if want := alpha.Ports.Ledger + 20000; state.Ports["participant_ledger_alpha"] != want {
		t.Errorf("captured alpha ledger port = %d, want %d", state.Ports["participant_ledger_alpha"], want)
	}
}

func TestRunUp_TopologyEmitsItsStepsInOrder(t *testing.T) {
	u := newTopologyUp(t)
	rec := &upRecorder{}
	yaml := labTopology + "auth:\n  keycloak:\n    admin: admin\n"
	if code := u.run(rec, &UpOptions{Name: "steps", Topology: &TopologyInput{YAML: []byte(yaml)}}); code != ExitSuccess {
		t.Fatalf("RunUp = %d: %s: %s", code, rec.summary, rec.cause)
	}
	want := []Step{StepLoadTopology, StepResolveVersion, StepAcquireLock, StepPlan, StepFetchSplice, StepPersistState, StepStartServices, StepWaitHealthy, StepCaptureJWTs, StepVerify}
	if !slices.Equal(rec.started, want) {
		t.Errorf("steps = %v, want %v", rec.started, want)
	}
	if rec.finished[StepPlan] != "2 generated validators · 0 dedicated synchronizers" {
		t.Errorf("plan detail = %q", rec.finished[StepPlan])
	}
	if !slices.Equal(rec.warnings, []string{"the topology:8:3: warning: auth.keycloak: ignored, because DevKit runs Splice LocalNet's HS256 auth"}) {
		t.Errorf("warnings = %q", rec.warnings)
	}
}

func TestRunUp_WithoutATopologySkipsTheTopologySteps(t *testing.T) {
	u := newTopologyUp(t)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "plain", Version: topologyTag}); code != ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.summary)
	}
	if slices.Contains(rec.started, StepLoadTopology) || slices.Contains(rec.started, StepPlan) {
		t.Errorf("steps = %v", rec.started)
	}
	if _, err := os.Stat(TopologyDir("plain")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a plain up wrote topology files: %v", err)
	}
}

func TestRunUp_ReplaysTheSavedTopologyWhenNoneIsPassed(t *testing.T) {
	u := newTopologyUp(t)
	first := u.mustUp("replay", labTopology)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "replay", Version: first.SpliceVersion}); code != ExitSuccess {
		t.Fatalf("replay = %d: %s: %s", code, rec.summary, rec.cause)
	}
	again, _ := registry.Read("replay")
	if again.Topology.Digest != first.Topology.Digest || again.Topology.Source != first.Topology.Source {
		t.Errorf("replayed topology = %+v, want %+v", again.Topology, first.Topology)
	}
	if !slices.Contains(u.composeFiles, filepath.Join(TopologyDir("replay"), render.ComposeFile)) {
		t.Errorf("replay dropped the topology overlay: %v", u.composeFiles)
	}
	if rec.finished[StepPlan] != "2 generated validators · 0 dedicated synchronizers · changes: none" {
		t.Errorf("plan detail = %q", rec.finished[StepPlan])
	}
}

func TestRunUp_ReorderingValidatorsKeepsTheirSlotsAndPorts(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("order", labTopology)
	before := savedPlanFor(t, "order")
	u.mustUp("order", "version: 1\nspliceVersion: 0.10.2\nvalidators:\n  - name: beta\n  - name: app-provider\n  - name: alpha\n")
	after := savedPlanFor(t, "order")
	for _, name := range []string{"alpha", "beta"} {
		b, a := nodeNamed(before, name), nodeNamed(after, name)
		if b.Slot != a.Slot || b.Ports != a.Ports || !slices.Equal(b.Databases, a.Databases) {
			t.Errorf("%s moved: slot %d→%d, ports %+v→%+v", name, b.Slot, a.Slot, b.Ports, a.Ports)
		}
	}
	if after.Nodes[1].Name != "beta" {
		t.Errorf("the new baseline did not take the new order: %v", after.Nodes)
	}
}

func TestRunUp_AFailedApplyKeepsThePriorBaseline(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("fail", labTopology)
	before := savedPlanFor(t, "fail")
	u.upErr = errors.New("compose up failed")
	code, _ := u.up("fail", labTopology+"    parties: [{hint: bob}]\n")
	if code != ExitRuntimeFailure {
		t.Fatalf("RunUp = %d, want ExitRuntimeFailure", code)
	}
	if after := savedPlanFor(t, "fail"); after.Digest != before.Digest {
		t.Errorf("baseline advanced to %s after a failed apply", after.Digest)
	}
	state, _ := registry.Read("fail")
	if state.Status != registry.StatusFailed {
		t.Errorf("status = %s", state.Status)
	}
}

func TestRunUp_AppliesProvisionChangesAgainstTheSavedPlan(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("prov", labTopology)
	code, rec := u.up("prov", labTopology+"    parties: [{hint: bob}]\n")
	if code != ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	if got := savedPlanFor(t, "prov").Parties; len(got) != 1 || got[0].Hint != "bob" {
		t.Errorf("baseline parties = %+v", got)
	}
	if !u.prov.node("beta").parties["bob::beta"] {
		t.Fatal("up recorded bob in the baseline without allocating him on beta")
	}
	last, err := LastVerifyReport("prov")
	if err != nil || last == nil {
		t.Fatalf("verify report %v, %v", last, err)
	}
	var bob *types.CheckResult
	for i := range last.Results {
		if last.Results[i].ID == "declared.party.beta.bob" {
			bob = &last.Results[i]
		}
	}
	if bob == nil || bob.Status != types.CheckPass {
		t.Fatalf("the verify step did not read bob back from beta: %+v", bob)
	}
}

func TestRunUp_RefusesChangesUpCannotApply(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("grow", labTopology)
	before := savedPlanFor(t, "grow")
	code, rec := u.up("grow", labTopology+"  - name: gamma\n")
	if code != ExitUserError || rec.failed != StepPlan {
		t.Fatalf("RunUp = %d at %s, want a refusal in the plan step", code, rec.failed)
	}
	for _, want := range []string{"only with --apply-restart", "validators.gamma", "localnet remove grow"} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("refusal %q lacks %q", rec.cause, want)
		}
	}
	if u.stub.upCalls != 0 {
		t.Error("compose ran after a refusal")
	}
	if after := savedPlanFor(t, "grow"); after.Digest != before.Digest {
		t.Error("a refused change advanced the baseline")
	}
	if copied, _ := os.ReadFile(filepath.Join(TopologyDir("grow"), TopologyInputFile)); string(copied) != labTopology {
		t.Error("a refused change replaced the saved topology")
	}
}

func seedPlainInstance(t *testing.T, name string) {
	t.Helper()
	s := registry.NewState(name, topologyTag)
	s.Status = registry.StatusStopped
	s.ComposeProject = "canton-" + name
	s.Topology = registry.BuiltinTopology(topologyTag, nil, nil, nil)
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func TestRunUp_RefusesToChangeAnInstanceWithoutASavedPlan(t *testing.T) {
	u := newTopologyUp(t)
	seedPlainInstance(t, "plain")
	code, rec := u.up("plain", labTopology)
	if code != ExitUserError || rec.failed != StepPlan {
		t.Fatalf("RunUp = %d at %s", code, rec.failed)
	}
	if !strings.Contains(rec.cause, "instance plain was not created from a topology") {
		t.Errorf("refusal = %q", rec.cause)
	}
	if _, err := os.Stat(TopologyDir("plain")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused up rendered topology files")
	}
}

func TestRunUp_AcceptsAnInferredBaselineWithNoChanges(t *testing.T) {
	u := newTopologyUp(t)
	seedPlainInstance(t, "same")
	data, err := topology.BuiltinYAML(registry.TopologyProfileDefault)
	if err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "same", Topology: &TopologyInput{YAML: data, Source: BuiltinTopologySource + registry.TopologyProfileDefault}})
	if code != ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	state, _ := registry.Read("same")
	if state.Topology.Profile != registry.TopologyProfileDefault || state.SpliceVersion != topologyTag {
		t.Errorf("topology = %+v on Splice %s", state.Topology, state.SpliceVersion)
	}
	savedPlanFor(t, "same")
}

func TestRunUp_RetriesAFirstTopologyUpThatNeverFinished(t *testing.T) {
	u := newTopologyUp(t)
	u.upErr = errors.New("compose up failed")
	if code, _ := u.up("retry", labTopology); code != ExitRuntimeFailure {
		t.Fatalf("first up = %d", code)
	}
	if plan, _ := readSavedPlan("retry"); plan != nil {
		t.Fatal("a failed first up saved a baseline")
	}
	u.upErr = nil
	u.mustUp("retry", labTopology+"  - name: gamma\n")
	if got := len(savedPlanFor(t, "retry").Nodes); got != 5 {
		t.Errorf("nodes = %d", got)
	}
}

func TestRunUp_TopologyRejectsConflictingSettings(t *testing.T) {
	cases := []struct {
		name string
		opts UpOptions
		want string
	}{
		{"port base", UpOptions{PortBase: 30000}, "drop the port base"},
		{"multi-sync profile", UpOptions{Profiles: []string{MultiSyncProfileName}}, "list app-synchronizer under dedicatedSynchronizers"},
		{"version", UpOptions{Version: "0.10.1"}, "the topology sets spliceVersion 0.10.2, but Splice 0.10.1 was requested"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := newTopologyUp(t)
			rec := &upRecorder{}
			opts := tc.opts
			opts.Name = "conflict"
			opts.Topology = &TopologyInput{YAML: []byte(labTopology)}
			if code := u.run(rec, &opts); code != ExitUserError || rec.failed != StepLoadTopology {
				t.Fatalf("RunUp = %d at %s", code, rec.failed)
			}
			if !strings.Contains(rec.cause, tc.want) {
				t.Errorf("error = %q, want %q", rec.cause, tc.want)
			}
		})
	}
}

func TestRunUp_ReportsTopologyIssuesWithTheirPosition(t *testing.T) {
	u := newTopologyUp(t)
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "bad", Topology: &TopologyInput{
		YAML:   []byte("version: 1\nspliceVersion: 0.10.2\nvalidators:\n  - name: alpha\n    partys: []\n"),
		Source: "/lab/localnet.yaml",
	}})
	if code != ExitUserError || rec.failed != StepLoadTopology {
		t.Fatalf("RunUp = %d at %s", code, rec.failed)
	}
	if rec.summary != "/lab/localnet.yaml is not valid" || !strings.HasPrefix(rec.cause, "/lab/localnet.yaml:5:5: error: validators[0].partys: ") {
		t.Errorf("failure = %q: %q", rec.summary, rec.cause)
	}
}

func TestRunUp_TopologyFallsBackToTheInstanceVersion(t *testing.T) {
	u := newTopologyUp(t)
	seedPlainInstance(t, "keep")
	data, _ := topology.BuiltinYAML(registry.TopologyProfileDefault)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "keep", Topology: &TopologyInput{YAML: data}}); code != ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	if rec.finished[StepLoadTopology] != "splice "+topologyTag {
		t.Errorf("load detail = %q", rec.finished[StepLoadTopology])
	}
}

func TestReplayNeedsTheSavedCopy(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("gone", topologyTag)
	s.Topology = &registry.Topology{Digest: "sha256:x"}
	in, err := savedTopologyInput("gone", s)
	if in != nil || err == nil || !strings.Contains(err.Error(), "pass the topology again") {
		t.Errorf("savedTopologyInput = %v, %v", in, err)
	}
	if in, err := savedTopologyInput("gone", registry.NewState("gone", topologyTag)); in != nil || err != nil {
		t.Errorf("an instance without a topology replays %v, %v", in, err)
	}
}

func TestReadSavedPlanRejectsOtherSchemas(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	dir := TopologyDir("schema")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, TopologyPlanFile), []byte(`{"schema_version": 2, "plan": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readSavedPlan("schema"); err == nil || !strings.Contains(err.Error(), "this DevKit reads version 1") {
		t.Errorf("err = %v", err)
	}
}

func TestHostPortConflictsNamesTheBusyPorts(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	busy := l.Addr().(*net.TCPAddr).Port
	err = hostPortConflicts([]registry.Participant{{Name: "alpha", HostPorts: map[string]int{registry.PortLedger: busy}}})
	var conflict *PortBaseConflict
	if !errors.As(err, &conflict) || !slices.Equal(conflict.Busy, []string{fmt.Sprintf("alpha ledger=%d", busy)}) {
		t.Errorf("err = %v", err)
	}
}

func TestDefaultParticipantPrefersAppProvider(t *testing.T) {
	for _, tc := range []struct {
		nodes []types.TopologyNode
		want  string
	}{
		{[]types.TopologyNode{{Name: "sv", Kind: topology.NodeKindSV}, {Name: "alpha", Kind: topology.NodeKindValidator}, {Name: "app-provider", Kind: topology.NodeKindValidator}}, "app-provider"},
		{[]types.TopologyNode{{Name: "sv", Kind: topology.NodeKindSV}, {Name: "alpha", Kind: topology.NodeKindValidator}}, "alpha"},
		{[]types.TopologyNode{{Name: "sv", Kind: topology.NodeKindSV}}, "sv"},
	} {
		if got := defaultParticipant(&types.TopologyPlan{Nodes: tc.nodes}); got != tc.want {
			t.Errorf("defaultParticipant = %q, want %q", got, tc.want)
		}
	}
}

func TestUpOptionsFromRequestCarriesTheTopology(t *testing.T) {
	opts := UpOptionsFromRequest(types.CreateInstanceRequest{Name: "lab", TopologyYAML: labTopology, TopologyBaseDir: "/lab"})
	if opts.Topology == nil || string(opts.Topology.YAML) != labTopology || !slices.Equal(opts.Topology.Dirs, []string{"/lab"}) || opts.Topology.Source != "" {
		t.Errorf("topology = %+v", opts.Topology)
	}
	if opts := UpOptionsFromRequest(types.CreateInstanceRequest{Name: "lab", TopologyYAML: labTopology}); opts.Topology.Dirs != nil {
		t.Errorf("dirs without a base dir = %v", opts.Topology.Dirs)
	}
	if opts := UpOptionsFromRequest(types.CreateInstanceRequest{Name: "vps", TopologyYAML: labTopology, IgnoreRemote: true}); !opts.IgnoreRemote {
		t.Error("ignore_remote is dropped")
	}
	if opts := UpOptionsFromRequest(types.CreateInstanceRequest{Name: "lab"}); opts.Topology != nil {
		t.Errorf("a plain request carries a topology: %+v", opts.Topology)
	}
}

func TestTopologyMemoryIsEmptyWithoutATopology(t *testing.T) {
	var none *topologyRun
	if none.memory() != (types.TopologyMemory{}) {
		t.Error("a missing topology adds memory")
	}
	run := &topologyRun{plan: &types.TopologyPlan{Memory: types.TopologyMemory{MinBytes: 9, RecommendedBytes: 12}}}
	if m := run.memory(); m.MinBytes != 9 || m.RecommendedBytes != 12 {
		t.Errorf("memory = %+v", m)
	}
}

func TestRenderWelcome_ListsOnlyTheWalletsOfDeclaredParticipants(t *testing.T) {
	s := registry.NewState("custom", topologyTag)
	s.Ports = map[string]int{"app_user_ui": 4485, "app_provider_ui": 4486, "sv_ui": 4487, "postgres": 4490}
	s.Topology = &registry.Topology{Participants: []registry.Participant{
		{Name: "sv", UIPortKey: "sv_ui", HasWalletUI: true},
		{Name: "app-provider", UIPortKey: "app_provider_ui", HasWalletUI: true},
		{Name: "alpha"},
	}}
	var out strings.Builder
	renderWelcome(&out, s.Name, topologyTag, s, time.Minute)
	if strings.Contains(out.String(), "app-user") || strings.Contains(out.String(), ":4485") {
		t.Errorf("welcome lists the app-user wallet with its participant absent:\n%s", out.String())
	}
	for _, want := range []string{"wallet.app-provider.custom.localhost:4486", "wallet.sv.custom.localhost:4487", "postgresql://localhost:4490"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("welcome is missing %s:\n%s", want, out.String())
		}
	}
}

func TestRunUp_StopsTheContainersLeftByAnUnfinishedOperation(t *testing.T) {
	cases := []struct {
		name    string
		status  registry.Status
		live    bool
		stopErr error
		want    int
		stops   bool
	}{
		{"failed with live containers", registry.StatusFailed, true, nil, ExitSuccess, true},
		{"partial with live containers", registry.StatusPartial, true, nil, ExitSuccess, true},
		{"failed without containers", registry.StatusFailed, false, nil, ExitSuccess, false},
		{"stopped", registry.StatusStopped, true, nil, ExitSuccess, false},
		{"stop fails", registry.StatusFailed, true, errors.New("compose down failed"), ExitRuntimeFailure, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := newTopologyUp(t)
			state := u.mustUp("unfinished", labTopology)
			state.Status = tc.status
			if err := registry.Write(state); err != nil {
				t.Fatal(err)
			}
			if tc.live {
				stubProjectContainers(t, "canton")
			}
			var stopped []string
			prev := stopProjectContainers
			t.Cleanup(func() { stopProjectContainers = prev })
			stopProjectContainers = func(_ context.Context, project string) error {
				stopped = append(stopped, project)
				return tc.stopErr
			}
			code, rec := u.up("unfinished", labTopology)
			if code != tc.want {
				t.Fatalf("RunUp = %d, want %d at %s: %s: %s", code, tc.want, rec.failed, rec.summary, rec.cause)
			}
			if got := slices.Equal(stopped, []string{state.ComposeProject}); got != tc.stops {
				t.Errorf("stopped %v, want a stop of %s: %v", stopped, state.ComposeProject, tc.stops)
			}
			warned := slices.ContainsFunc(rec.warnings, func(w string) bool { return strings.Contains(w, "did not finish") })
			if warned != tc.stops {
				t.Errorf("warnings = %v", rec.warnings)
			}
		})
	}
}
