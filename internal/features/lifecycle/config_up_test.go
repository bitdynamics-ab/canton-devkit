package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

const configTag = "0.10.2"

const labConfig = `version: 1
spliceVersion: 0.10.2
validators:
  - name: app-provider
  - name: alpha
  - name: beta
`

type upRecorder struct {
	progress.NopProgress
	started  []progress.Step
	finished map[progress.Step]string
	failed   progress.Step
	summary  string
	cause    string
	code     ErrorCode
	warnings []string
	done     string
	out      strings.Builder
}

func (r *upRecorder) Out() io.Writer { return &r.out }

func (r *upRecorder) StartStep(s progress.Step, _ string) { r.started = append(r.started, s) }

func (r *upRecorder) FinishStep(s progress.Step, detail string) {
	if r.finished == nil {
		r.finished = map[progress.Step]string{}
	}
	r.finished[s] = detail
}

func (r *upRecorder) FailStep(s progress.Step, summary string, cause error) {
	r.failed, r.summary, r.code = s, summary, progress.CodeOf(cause)
	if cause != nil {
		r.cause = cause.Error()
	}
}

func (r *upRecorder) Done(detail string) { r.done = detail }

func (r *upRecorder) Warn(m string) { r.warnings = append(r.warnings, m) }

func (r *upRecorder) warnedOf(text string) bool {
	return slices.ContainsFunc(r.warnings, func(w string) bool { return strings.Contains(w, text) })
}

type configUp struct {
	t            *testing.T
	projectDir   string
	composeFiles []string
	profiles     []string
	stub         *composeRunnerStub
	prov         *fakeProvisionClients
	cancel       context.CancelFunc
	upErr        error
	onWait       func()
	preflight    bool
}

type waitHook struct {
	*composeRunnerStub
	onWait func()
}

func (w waitHook) WaitForHealthy(ctx context.Context) error {
	if w.onWait != nil {
		w.onWait()
	}
	return w.composeRunnerStub.WaitForHealthy(ctx)
}

func isolateWithoutDocker(t *testing.T) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
}

func requireNoRecord(t *testing.T, name string) {
	t.Helper()
	if _, err := registry.Read(name); !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("%s is registered: %v", name, err)
	}
}

func newConfigUp(t *testing.T) *configUp {
	t.Helper()
	isolateWithoutDocker(t)
	stubProjectContainers(t)
	stubPublishedPorts(t, func(service string, internal int) (int, bool) {
		return internal + 20000, service == "canton" && internal != 10013
	})
	return &configUp{t: t, projectDir: fakeSpliceProject(t), prov: fakeProvisioning(t)}
}

func (u *configUp) run(prog progress.Progress, opts *UpOptions) int {
	u.t.Helper()
	u.stub = &composeRunnerStub{upErr: u.upErr}
	opts.SkipPreflight = !u.preflight
	opts.KnownProfiles = Feature().Profiles
	opts.FetchFn = func(context.Context, splice.Version, string, io.Writer) (string, error) {
		return u.projectDir, nil
	}
	opts.NewRunner = func(_ string, files, _, profiles []string, _ string, _ io.Writer) composeOps {
		u.composeFiles, u.profiles = files, profiles
		return waitHook{u.stub, u.onWait}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	u.cancel = cancel
	return RunUp(ctx, prog, opts)
}

func labInput(yaml string) *localnetconfig.Input {
	return &localnetconfig.Input{YAML: []byte(yaml), Source: "/lab/localnet.yaml"}
}

func (u *configUp) up(name, yaml string) (int, *upRecorder) {
	u.t.Helper()
	rec := &upRecorder{}
	return u.run(rec, &UpOptions{Name: name, Config: labInput(yaml)}), rec
}

func (u *configUp) mustUp(name, yaml string) *registry.State {
	u.t.Helper()
	code, rec := u.up(name, yaml)
	if code != exitcode.ExitSuccess {
		u.t.Fatalf("RunUp = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	return readState(u.t, name)
}

func configDir(name string) string {
	return filepath.Join(registry.DataDirFor(name), localnetconfig.DirName)
}

func savedPlanFor(t *testing.T, name string) *types.LocalNetConfigPlan {
	t.Helper()
	plan, err := localnetconfig.SavedPlan(readState(t, name))
	if err != nil || plan == nil {
		t.Fatalf("saved plan = %v, %v", plan, err)
	}
	return plan
}

func nodeNamed(plan *types.LocalNetConfigPlan, name string) types.LocalNetConfigNode {
	for _, n := range plan.Nodes {
		if n.Name == name {
			return n
		}
	}
	return types.LocalNetConfigNode{}
}

func TestRunUp_AConfigCreatesTheInstanceAndSavesItsFirstBaseline(t *testing.T) {
	u := newConfigUp(t)
	state := u.mustUp("lab", labConfig)

	dir := configDir("lab")
	if got := u.composeFiles[len(u.composeFiles)-1]; got != filepath.Join(dir, render.ComposeFile) {
		t.Errorf("last compose file = %s, want the overlay of the config", got)
	}
	if !slices.Equal(state.ComposeFiles, u.composeFiles) {
		t.Errorf("state compose files = %v, runner saw %v", state.ComposeFiles, u.composeFiles)
	}
	if copied, _ := os.ReadFile(filepath.Join(dir, localnetconfig.InputFile)); string(copied) != labConfig {
		t.Errorf("config copy = %q", copied)
	}
	plan := savedPlanFor(t, "lab")
	if state.Topology.Digest != plan.Digest || state.Topology.Applied != plan.Digest || state.Topology.Source != "/lab/localnet.yaml" || state.Topology.Profile != registry.TopologyProfileCustom {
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
	env, _ := os.ReadFile(filepath.Join(registry.DataDirFor("lab"), OverlayEnvFile))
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

func TestRunUp_RecordsThePublishedPortsOfAConfig(t *testing.T) {
	u := newConfigUp(t)
	stubPublishedPorts(t, func(_ string, internal int) (int, bool) { return internal + 30000, true })

	state := u.mustUp("ports", labConfig)

	alpha := nodeNamed(savedPlanFor(t, "ports"), "alpha")
	if state.Ports["participant_ledger_alpha"] != alpha.Ports.Ledger+30000 {
		t.Errorf("alpha ledger = %d", state.Ports["participant_ledger_alpha"])
	}
	if state.Ports[PortCantonMetrics] != 40013 || state.Ports[PortSpliceMetrics] != 40013 {
		t.Errorf("metrics ports = %d, %d", state.Ports[PortCantonMetrics], state.Ports[PortSpliceMetrics])
	}
	if want := alpha.Ports.ValidatorAdmin + 30000; state.Ports["validator_admin_alpha"] != want {
		t.Errorf("validator port of alpha = %d, want %d in %v", state.Ports["validator_admin_alpha"], want, state.Ports)
	}
	if state.Credentials["alpha"].JWT == "" {
		t.Error("no token for the generated validator")
	}
}

func TestRunUp_AConfigEmitsItsStepsInOrder(t *testing.T) {
	u := newConfigUp(t)
	rec := &upRecorder{}
	yaml := labConfig + "auth:\n  keycloak:\n    admin: admin\n"
	if code := u.run(rec, &UpOptions{Name: "steps", Config: &localnetconfig.Input{YAML: []byte(yaml)}}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s: %s", code, rec.summary, rec.cause)
	}
	want := []progress.Step{progress.StepLoadConfig, progress.StepResolveVersion, progress.StepAcquireLock, progress.StepPlan,
		progress.StepFetchSplice, progress.StepPersistState, progress.StepStartServices, progress.StepWaitHealthy, progress.StepCaptureJWTs, progress.StepVerify}
	if !slices.Equal(rec.started, want) {
		t.Errorf("steps = %v, want %v", rec.started, want)
	}
	if rec.finished[progress.StepPlan] != "2 generated validators · 0 dedicated synchronizers" {
		t.Errorf("plan detail = %q", rec.finished[progress.StepPlan])
	}
	if !slices.Equal(rec.warnings, []string{"the LocalNet config:8:3: warning: auth.keycloak: ignored, because DevKit runs Splice LocalNet's HS256 auth"}) {
		t.Errorf("warnings = %q", rec.warnings)
	}
}

func TestRunUp_WithoutAConfigSkipsItsSteps(t *testing.T) {
	u := newConfigUp(t)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "plain", Version: configTag}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.summary)
	}
	if slices.Contains(rec.started, progress.StepLoadConfig) || slices.Contains(rec.started, progress.StepPlan) {
		t.Errorf("steps = %v", rec.started)
	}
	if _, err := os.Stat(configDir("plain")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a plain up wrote the files of a config: %v", err)
	}
	if ports := readState(t, "plain").Ports; slices.ContainsFunc(slices.Collect(maps.Keys(ports)), func(k string) bool { return strings.HasPrefix(k, "validator_admin_") }) {
		t.Errorf("a plain up recorded validator ports: %v", ports)
	}
}

func TestRunUp_ReplaysTheSavedConfigWhenNoneIsPassed(t *testing.T) {
	u := newConfigUp(t)
	first := u.mustUp("replay", labConfig)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "replay", Version: first.SpliceVersion}); code != exitcode.ExitSuccess {
		t.Fatalf("replay = %d: %s: %s", code, rec.summary, rec.cause)
	}
	again := readState(t, "replay")
	if again.Topology.Digest != first.Topology.Digest || again.Topology.Source != first.Topology.Source {
		t.Errorf("replayed topology = %+v, want %+v", again.Topology, first.Topology)
	}
	if !slices.Contains(u.composeFiles, filepath.Join(configDir("replay"), render.ComposeFile)) {
		t.Errorf("replay dropped the overlay of the config: %v", u.composeFiles)
	}
	if rec.finished[progress.StepPlan] != "2 generated validators · 0 dedicated synchronizers · changes: none" {
		t.Errorf("plan detail = %q", rec.finished[progress.StepPlan])
	}
}

func TestRunUp_ReplaysADedicatedSynchronizerWithItsProfiles(t *testing.T) {
	u := newConfigUp(t)
	data, err := localnetconfig.BuiltinYAML(registry.TopologyProfileMultiSync)
	if err != nil {
		t.Fatal(err)
	}
	yaml := "spliceVersion: " + configTag + "\n" + string(data)
	first := u.mustUp("sync", yaml)
	if !slices.Contains(first.Profiles, multiSyncProfile) || !first.SynchronizersBootstrapped {
		t.Fatalf("profiles %v, bootstrapped %v", first.Profiles, first.SynchronizersBootstrapped)
	}
	if !slices.Contains(first.Topology.Synchronizers, registry.Synchronizer{Alias: registry.AppSynchronizerAlias, Kind: registry.SynchronizerKindDedicated}) {
		t.Fatalf("synchronizers = %+v", first.Topology.Synchronizers)
	}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "sync"}); code != exitcode.ExitSuccess {
		t.Fatalf("replay = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	if again := readState(t, "sync"); !slices.Equal(again.Profiles, first.Profiles) {
		t.Errorf("replayed profiles = %v, want %v", again.Profiles, first.Profiles)
	}
	if rec.warnedOf("profiles") {
		t.Errorf("the profile of the config counts as an opt-in: %q", rec.warnings)
	}
}

func TestRunUp_ReorderingValidatorsKeepsTheirSlotsAndPorts(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("order", labConfig)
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

func TestRunUp_AFailedUpKeepsThePriorBaseline(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("fail", labConfig)
	before := savedPlanFor(t, "fail")
	u.upErr = errors.New("compose up failed")
	code, _ := u.up("fail", labConfig+"    parties: [{hint: bob}]\n")
	if code != exitcode.ExitRuntimeFailure {
		t.Fatalf("RunUp = %d, want ExitRuntimeFailure", code)
	}
	if after := savedPlanFor(t, "fail"); after.Digest != before.Digest {
		t.Errorf("baseline advanced to %s after a failed up", after.Digest)
	}
	if state := readState(t, "fail"); state.Status != registry.StatusFailed || state.Topology.Applied != before.Digest {
		t.Errorf("status = %s, applied %s", state.Status, state.Topology.Applied)
	}
}

func TestRunUp_TakesPartiesAndPackagesAgainstTheSavedPlan(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("prov", labConfig)
	code, rec := u.up("prov", labConfig+"    parties: [{hint: bob}]\n")
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	if got := savedPlanFor(t, "prov").Parties; len(got) != 1 || got[0].Hint != "bob" {
		t.Errorf("baseline parties = %+v", got)
	}
	if !u.prov.node("beta").parties["bob::beta"] {
		t.Error("up recorded bob in the baseline without allocating him on beta")
	}
	if rec.finished[progress.StepPlan] != "2 generated validators · 0 dedicated synchronizers · changes: provision" {
		t.Errorf("plan detail = %q", rec.finished[progress.StepPlan])
	}
}

func TestRunUp_RefusesChangesUpCannotApply(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("grow", labConfig)
	before := savedPlanFor(t, "grow")
	for _, tc := range []struct {
		name, yaml string
		says       []string
	}{
		{"restart", labConfig + "  - name: gamma\n", []string{"restart  validators.gamma", "only with --apply-restart, which keeps the ledger data"}},
		{"recreate", strings.Replace(labConfig, "  - name: beta\n", "", 1), []string{"recreate  validators.beta", "only with --recreate, which deletes the ledger data"}},
	} {
		code, rec := u.up("grow", tc.yaml)
		if code != exitcode.ExitUserError || rec.failed != progress.StepPlan {
			t.Fatalf("%s: RunUp = %d at %s, want a refusal in the plan step", tc.name, code, rec.failed)
		}
		for _, want := range append(tc.says, "To keep the instance as it is, undo them in the file.") {
			if !strings.Contains(rec.cause, want) {
				t.Errorf("%s: refusal %q lacks %q", tc.name, rec.cause, want)
			}
		}
		if u.stub.upCalls != 0 {
			t.Errorf("%s: compose ran after a refusal", tc.name)
		}
	}
	if after := savedPlanFor(t, "grow"); after.Digest != before.Digest {
		t.Error("a refused change advanced the baseline")
	}
	if copied, _ := os.ReadFile(filepath.Join(configDir("grow"), localnetconfig.InputFile)); string(copied) != labConfig {
		t.Error("a refused change replaced the saved config")
	}
}

func TestRunUp_RefusesToDropWhatTheFileDeclared(t *testing.T) {
	const declared = labConfig + "    parties: [{hint: bob, amulets: 5}, {hint: carol}]\n    users: [{id: bobby}]\n"
	u := newConfigUp(t)
	u.mustUp("drop", declared)
	before := savedPlanFor(t, "drop")
	for _, tc := range []struct{ name, old, new, says string }{
		{"party", ", {hint: carol}", "", "recreate  validators.beta.parties.carol: removes party carol"},
		{"renamed party", "hint: carol", "hint: caroline", "recreate  validators.beta.parties.carol: removes party carol"},
		{"smaller balance", "amulets: 5", "amulets: 1", "recreate  validators.beta.parties.bob.amulets: lowers the Amulet balance"},
		{"user", "    users: [{id: bobby}]\n", "", "recreate  validators.beta.users.bobby: removes user bobby"},
	} {
		code, rec := u.up("drop", strings.Replace(declared, tc.old, tc.new, 1))
		if code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, tc.says) || !strings.Contains(rec.cause, "To keep the instance as it is, undo them in the file.") {
			t.Errorf("%s: RunUp = %d at %s: %s", tc.name, code, rec.failed, rec.cause)
		}
	}
	if after := savedPlanFor(t, "drop"); after.Digest != before.Digest {
		t.Error("a refused change advanced the baseline")
	}
}

func seedPlainInstance(t *testing.T, name string) {
	t.Helper()
	s := registry.NewState(name, configTag)
	s.Status = registry.StatusStopped
	s.ComposeProject = "canton-" + name
	s.Topology = registry.BuiltinTopology(configTag, nil, nil, nil)
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func TestRunUp_RefusesToChangeAnInstanceWithoutASavedPlan(t *testing.T) {
	u := newConfigUp(t)
	seedPlainInstance(t, "plain")
	code, rec := u.up("plain", labConfig)
	if code != exitcode.ExitUserError || rec.failed != progress.StepPlan {
		t.Fatalf("RunUp = %d at %s", code, rec.failed)
	}
	if !strings.Contains(rec.cause, "instance plain was not created from a LocalNet config") || !strings.Contains(rec.cause, "To keep the instance as it is, run up without --file.") {
		t.Errorf("refusal = %q", rec.cause)
	}
	if _, err := os.Stat(configDir("plain")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused up wrote the files of the config")
	}
}

func TestRunUp_AcceptsAnInferredBaselineWithNoChanges(t *testing.T) {
	u := newConfigUp(t)
	seedPlainInstance(t, "same")
	data, err := localnetconfig.BuiltinYAML(registry.TopologyProfileDefault)
	if err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "same", Config: &localnetconfig.Input{YAML: data, Source: localnetconfig.BuiltinSource + registry.TopologyProfileDefault}})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	state := readState(t, "same")
	if state.Topology.Profile != registry.TopologyProfileDefault || state.SpliceVersion != configTag {
		t.Errorf("topology = %+v on Splice %s", state.Topology, state.SpliceVersion)
	}
	savedPlanFor(t, "same")
}

func TestRunUp_AcceptsTheExportOfAPlainInstanceInsideADamlProject(t *testing.T) {
	u := newConfigUp(t)
	seedPlainInstance(t, "same")
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "daml.yaml"), []byte("name: my-app\nversion: 1.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := localnetconfig.ImplicitYAML(readState(t, "same"))
	if err != nil {
		t.Fatal(err)
	}
	in := labInput(string(data))
	in.Project = localnetconfig.DamlProject{Dir: project, Default: true}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "same", Config: in}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if plan := savedPlanFor(t, "same"); len(plan.Packages) != 0 {
		t.Errorf("packages %+v", plan.Packages)
	}
}

func TestRunUp_RetriesAFirstUpThatNeverFinished(t *testing.T) {
	u := newConfigUp(t)
	u.upErr = errors.New("compose up failed")
	if code, _ := u.up("retry", labConfig); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("first up = %d", code)
	}
	if plan, _ := localnetconfig.SavedPlan(readState(t, "retry")); plan != nil {
		t.Fatal("a failed first up saved a baseline")
	}
	u.upErr = nil
	u.mustUp("retry", labConfig+"  - name: gamma\n")
	if got := len(savedPlanFor(t, "retry").Nodes); got != 5 {
		t.Errorf("nodes = %d", got)
	}
}

func TestRunUp_AConfigRejectsConflictingSettings(t *testing.T) {
	cases := []struct {
		name string
		opts UpOptions
		want string
	}{
		{"port base", UpOptions{PortBase: 30000}, "drop the port base"},
		{"version", UpOptions{Version: "0.10.1"}, "the LocalNet config sets spliceVersion 0.10.2, but Splice 0.10.1 was requested"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := newConfigUp(t)
			rec := &upRecorder{}
			opts := tc.opts
			opts.Name = "conflict"
			opts.Config = &localnetconfig.Input{YAML: []byte(labConfig)}
			if code := u.run(rec, &opts); code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig {
				t.Fatalf("RunUp = %d at %s", code, rec.failed)
			}
			if !strings.Contains(rec.cause, tc.want) {
				t.Errorf("error = %q, want %q", rec.cause, tc.want)
			}
		})
	}
}

func TestRunUp_ReportsConfigIssuesWithTheirPosition(t *testing.T) {
	u := newConfigUp(t)
	code, rec := u.up("bad", "version: 1\nspliceVersion: 0.10.2\nvalidators:\n  - name: alpha\n    partys: []\n")
	if code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig {
		t.Fatalf("RunUp = %d at %s", code, rec.failed)
	}
	if rec.summary != "/lab/localnet.yaml is not valid" || !strings.HasPrefix(rec.cause, "/lab/localnet.yaml:5:5: error: validators[0].partys: ") {
		t.Errorf("failure = %q: %q", rec.summary, rec.cause)
	}
	requireNoRecord(t, "bad")
}

func TestRunUp_AConfigFallsBackToTheInstanceVersion(t *testing.T) {
	u := newConfigUp(t)
	seedPlainInstance(t, "keep")
	data, _ := localnetconfig.BuiltinYAML(registry.TopologyProfileDefault)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "keep", Config: &localnetconfig.Input{YAML: data}}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	if rec.finished[progress.StepLoadConfig] != "splice "+configTag {
		t.Errorf("load detail = %q", rec.finished[progress.StepLoadConfig])
	}
}

func basePortWithBusy(t *testing.T, offset int) int {
	t.Helper()
	for range 100 {
		base := 10000 + rand.IntN(10000)
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+offset))
		if err != nil {
			continue
		}
		_, err = DeriveUIPorts(uiports.EnvVars(), base)
		if offset >= len(uiports.EnvVars()) && err != nil {
			_ = ln.Close()
			continue
		}
		t.Cleanup(func() { _ = ln.Close() })
		return base
	}
	t.Fatal("found no base port to occupy")
	return 0
}

func TestRunUp_ABusyBasePortNamesTheSettingOfTheFile(t *testing.T) {
	u := newConfigUp(t)
	base := basePortWithBusy(t, 0)
	code, rec := u.up("busy", fmt.Sprintf("basePort: %d\n%s", base, labConfig))
	if code != exitcode.ExitPreflightFail || rec.failed != progress.StepPersistState || rec.code != ErrCodePortsInUse {
		t.Fatalf("RunUp = %d at %s (%s): %s", code, rec.failed, rec.code, rec.summary)
	}
	for _, want := range []string{"pick a different basePort", "`localnet up busy --file /lab/localnet.yaml`"} {
		if !strings.Contains(rec.summary, want) {
			t.Errorf("refusal %q lacks %q", rec.summary, want)
		}
	}
}

func TestRunUp_NamesTheBusyPortOfAGeneratedValidator(t *testing.T) {
	u := newConfigUp(t)
	alpha := nodeNamed(planReportFor("basePort: 10000\n"+labConfig, "busy").Plan, "alpha")
	offset := alpha.HostPorts.Ledger - 10000
	base := basePortWithBusy(t, offset)
	code, rec := u.up("busy", fmt.Sprintf("basePort: %d\n%s", base, labConfig))
	if code != exitcode.ExitPreflightFail || rec.failed != progress.StepPersistState || rec.code != ErrCodePortsInUse {
		t.Fatalf("RunUp = %d at %s (%s): %s", code, rec.failed, rec.code, rec.summary)
	}
	if want := fmt.Sprintf("alpha ledger=%d", base+offset); !strings.Contains(rec.summary, want) {
		t.Errorf("refusal %q lacks %q", rec.summary, want)
	}
	if u.stub.upCalls != 0 {
		t.Error("compose ran with a busy port")
	}
}

func TestUpOptions_CommandNamesTheConfig(t *testing.T) {
	for _, tc := range []struct {
		opts UpOptions
		want string
	}{
		{UpOptions{Name: "lab"}, "localnet up lab"},
		{UpOptions{Name: "lab", Config: &localnetconfig.Input{}}, "localnet up lab"},
		{UpOptions{Name: "lab", Config: &localnetconfig.Input{Source: "/lab/localnet.yaml"}, IgnoreRemote: true}, "localnet up lab --file /lab/localnet.yaml --ignore-remote"},
		{UpOptions{Name: "lab", Config: &localnetconfig.Input{Source: localnetconfig.BuiltinSource + "multi-sync"}}, "localnet up lab --file multi-sync"},
		{UpOptions{Name: "lab", Config: &localnetconfig.Input{Source: "/lab files/localnet.yaml"}}, "localnet up lab --file " + shellArgument(runtime.GOOS, "/lab files/localnet.yaml")},
		{UpOptions{Name: "lab", Config: &localnetconfig.Input{Source: "/lab/localnet.yaml"}, SkipProvision: true}, "localnet up lab --file /lab/localnet.yaml --skip-provision"},
		{UpOptions{Name: "lab", Config: &localnetconfig.Input{Source: "/lab/localnet.yaml"}, ApplyRestart: true}, "localnet up lab --file /lab/localnet.yaml --apply-restart"},
		{UpOptions{Name: "lab", Recreate: true, SkipVerify: true}, "localnet up lab --recreate --skip-verify"},
	} {
		if got := tc.opts.command(); got != tc.want {
			t.Errorf("command = %q, want %q", got, tc.want)
		}
	}
}

func TestShellArgument(t *testing.T) {
	for _, tc := range []struct{ goos, path, want string }{
		{"linux", "/lab/localnet.yaml", "/lab/localnet.yaml"},
		{"linux", "/lab files/bob's.yaml", `'/lab files/bob'\''s.yaml'`},
		{"linux", `C:\lab\localnet.yaml`, `'C:\lab\localnet.yaml'`},
		{"windows", `C:\lab\localnet.yaml`, `C:\lab\localnet.yaml`},
		{"windows", `C:\lab files\localnet.yaml`, `"C:\lab files\localnet.yaml"`},
	} {
		if got := shellArgument(tc.goos, tc.path); got != tc.want {
			t.Errorf("shellArgument(%s, %q) = %s, want %s", tc.goos, tc.path, got, tc.want)
		}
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
	sv := types.LocalNetConfigNode{Name: "sv", Kind: localnetconfig.NodeKindSV}
	alpha := types.LocalNetConfigNode{Name: "alpha", Kind: localnetconfig.NodeKindValidator}
	provider := types.LocalNetConfigNode{Name: "app-provider", Kind: localnetconfig.NodeKindValidator}
	for _, tc := range []struct {
		nodes []types.LocalNetConfigNode
		want  string
	}{
		{[]types.LocalNetConfigNode{sv, alpha, provider}, "app-provider"},
		{[]types.LocalNetConfigNode{sv, alpha}, "alpha"},
		{[]types.LocalNetConfigNode{sv}, "sv"},
	} {
		if got := defaultParticipant(&types.LocalNetConfigPlan{Nodes: tc.nodes}); got != tc.want {
			t.Errorf("defaultParticipant = %q, want %q", got, tc.want)
		}
	}
}

func TestUpOptionsFromRequestCarriesTheConfig(t *testing.T) {
	from := func(req types.CreateInstanceRequest) *UpOptions { return upOptionsFromRequest(req, nil) }
	opts := from(types.CreateInstanceRequest{Name: "lab", ConfigYAML: labConfig, ConfigBaseDir: "/lab"})
	if opts.Config == nil || string(opts.Config.YAML) != labConfig || !slices.Equal(opts.Config.Dirs, []string{"/lab"}) || opts.Config.Source != "" {
		t.Errorf("config = %+v", opts.Config)
	}
	if opts := from(types.CreateInstanceRequest{Name: "lab", ConfigYAML: labConfig}); opts.Config.Dirs != nil {
		t.Errorf("dirs without a base dir = %v", opts.Config.Dirs)
	}
	if opts := from(types.CreateInstanceRequest{Name: "vps", ConfigYAML: labConfig, IgnoreRemote: true}); !opts.IgnoreRemote {
		t.Error("ignore_remote is dropped")
	}
	if opts := from(types.CreateInstanceRequest{Name: "lab"}); opts.Config != nil {
		t.Errorf("a plain request carries a config: %+v", opts.Config)
	}
	for _, builtin := range localnetconfig.BuiltinsReport().Builtins {
		opts := from(types.CreateInstanceRequest{Name: "lab", ConfigYAML: builtin.YAML})
		if want := localnetconfig.BuiltinSource + builtin.Name; opts.Config.Source != want {
			t.Errorf("source of the built-in file %s = %q, want %q", builtin.Name, opts.Config.Source, want)
		}
	}
}

func TestRunUp_PreflightAsksForTheMemoryOfThePlan(t *testing.T) {
	u := newConfigUp(t)
	u.preflight = true
	var asked docker.Options
	prev := runDockerPreflight
	t.Cleanup(func() { runDockerPreflight = prev })
	runDockerPreflight = func(_ context.Context, opts docker.Options) *docker.Report {
		asked = opts
		return &docker.Report{}
	}
	v, err := splice.Resolve(configTag)
	if err != nil {
		t.Fatal(err)
	}
	minimum, recommended := splice.MinMemoryFor(v), splice.RecommendedMemoryFor(v)

	if code := u.run(&upRecorder{}, &UpOptions{Name: "plain", Version: configTag}); code != exitcode.ExitSuccess || asked.MinMemoryBytes != minimum || asked.RecommendedMemoryBytes != recommended {
		t.Errorf("plain up = %d, asks for %d and %d bytes; want %d and %d", code, asked.MinMemoryBytes, asked.RecommendedMemoryBytes, minimum, recommended)
	}
	u.mustUp("lab", labConfig)
	memory := savedPlanFor(t, "lab").Memory
	if memory.MinBytes <= minimum || asked.MinMemoryBytes != memory.MinBytes || asked.RecommendedMemoryBytes != max(recommended, memory.RecommendedBytes) {
		t.Errorf("up with a config asks for %d and %d bytes; the plan needs %+v", asked.MinMemoryBytes, asked.RecommendedMemoryBytes, memory)
	}
}

func TestConfigMemoryIsEmptyWithoutAConfig(t *testing.T) {
	var none *configRun
	if none.memory() != (types.LocalNetConfigMemory{}) {
		t.Error("a missing config adds memory")
	}
	run := &configRun{plan: &types.LocalNetConfigPlan{Memory: types.LocalNetConfigMemory{MinBytes: 9, RecommendedBytes: 12}}}
	if m := run.memory(); m.MinBytes != 9 || m.RecommendedBytes != 12 {
		t.Errorf("memory = %+v", m)
	}
}

func TestRenderWelcome_ListsOnlyTheWalletsOfDeclaredParticipants(t *testing.T) {
	s := registry.NewState("custom", configTag)
	s.Ports = map[string]int{"app_user_ui": 4485, "app_provider_ui": 4486, "sv_ui": 4487, "postgres": 4490}
	s.Topology = &registry.Topology{Participants: []registry.Participant{
		{Name: "sv", UIPortKey: "sv_ui", HasWalletUI: true},
		{Name: "app-provider", UIPortKey: "app_provider_ui", HasWalletUI: true},
		{Name: "alpha"},
	}}
	var out strings.Builder
	renderWelcome(&out, s.Name, configTag, s, time.Minute)
	if strings.Contains(out.String(), "app-user") || strings.Contains(out.String(), ":4485") {
		t.Errorf("welcome lists the app-user wallet with its participant absent:\n%s", out.String())
	}
	for _, want := range []string{"wallet.app-provider.custom.localhost:4486", "wallet.sv.custom.localhost:4487", "postgresql://localhost:4490"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("welcome is missing %s:\n%s", want, out.String())
		}
	}
}
