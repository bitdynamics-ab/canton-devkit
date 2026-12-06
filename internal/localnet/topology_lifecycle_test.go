package localnet

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

func stopped(t *testing.T, name string) {
	t.Helper()
	s, err := registry.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	s.Status = registry.StatusStopped
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func (u *topologyUp) start(opts *StartOptions, live bool) (int, *upRecorder, string) {
	u.t.Helper()
	rec := &upRecorder{}
	opts.listContainers = func(context.Context, string) ([]containers.Info, error) {
		if !live {
			return nil, nil
		}
		return []containers.Info{{Service: "canton", State: "exited"}}, nil
	}
	opts.NewRunner = fakeStarter(starterFn{
		start: func(context.Context) error { return nil },
		wait:  func(context.Context) error { return nil },
	})
	opts.runUp = func(_ context.Context, prog Progress, o *UpOptions) int { return u.run(prog, o) }
	var out, errw bytes.Buffer
	code := RunStart(context.Background(), rec, &out, &errw, opts)
	return code, rec, out.String() + errw.String()
}

func TestRunStart_ReplaysTheTopologyWhenTheContainersWereRemoved(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("prov", provisionedLab)
	stopped(t, "prov")

	code, rec, out := u.start(&StartOptions{Name: "prov"}, false)
	if code != ExitSuccess {
		t.Fatalf("RunStart = %d at %s: %s %s", code, rec.failed, rec.cause, out)
	}
	if rec.finished[StepLoadTopology] == "" || !slices.Contains(rec.started, StepProvision) {
		t.Fatalf("steps %v: start must replay the saved topology and provision it", rec.started)
	}
	if slices.Contains(rec.started, StepVerify) {
		t.Fatal("start verified without --verify")
	}
	state, _ := registry.Read("prov")
	if state.Status != registry.StatusRunning || state.Topology.Source != "/lab/localnet.yaml" || len(state.Topology.Participants) < 2 {
		t.Fatalf("state after the replay: %s %+v", state.Status, state.Topology)
	}

	stopped(t, "prov")
	u.prov.node("beta").forget = true
	code, rec, _ = u.start(&StartOptions{Name: "prov", Verify: true}, false)
	if code != ExitCheckFailed || rec.failed != StepVerify {
		t.Fatalf("RunStart --verify = %d at %s, want exit 5 at verify", code, rec.failed)
	}
}

func TestRunStart_VerifiesAfterAFastStartOnlyWhenAsked(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("prov", provisionedLab)
	u.prov.node("beta").forget = true

	stopped(t, "prov")
	if code, rec, out := u.start(&StartOptions{Name: "prov"}, true); code != ExitSuccess || len(rec.started) != 0 {
		t.Fatalf("plain start = %d, steps %v: %s", code, rec.started, out)
	}

	stopped(t, "prov")
	code, rec, out := u.start(&StartOptions{Name: "prov", Verify: true}, true)
	if code != ExitCheckFailed || !strings.Contains(rec.cause, "declared.user.beta.issuer-app") {
		t.Fatalf("start --verify = %d, cause %q: %s", code, rec.cause, out)
	}

	u.prov.node("beta").forget = false
	if code, rec, out := u.start(&StartOptions{Name: "prov", Verify: true}, true); code != ExitSuccess || !strings.Contains(out, "already running") || rec.finished[StepVerify] == "" {
		t.Fatalf("start --verify on a running instance = %d: %s", code, out)
	}
}

func TestRunStart_VerifyNeedsATopologyAndTheWait(t *testing.T) {
	seedRunningInstance(t, "demo")
	stopped(t, "demo")
	noUp := func(context.Context, Progress, *UpOptions) int { t.Fatal("must not run up"); return 0 }
	for _, tc := range []struct {
		opts StartOptions
		want string
	}{
		{StartOptions{Name: "demo", Verify: true}, "was not created from a topology file"},
		{StartOptions{Name: "fresh", Verify: true}, "no topology to verify"},
		{StartOptions{Name: "demo", Verify: true, SkipWait: true}, "drop --no-wait"},
	} {
		opts := tc.opts
		opts.runUp = noUp
		var out, errw bytes.Buffer
		if code := RunStart(context.Background(), NewTextProgress(&out, &errw), &out, &errw, &opts); code != ExitUserError || !strings.Contains(errw.String(), tc.want) {
			t.Errorf("%+v: exit %d, %q", tc.opts, code, errw.String())
		}
	}
}

func (u *topologyUp) apply(opts *TopologyApplyOptions) (int, *upRecorder) {
	u.t.Helper()
	rec := &upRecorder{}
	return RunTopologyApply(context.Background(), rec, opts), rec
}

func labInput(yaml string) *TopologyInput {
	return &TopologyInput{YAML: []byte(yaml), Source: "/lab/localnet.yaml"}
}

func TestRunTopologyApply_ProvisionsTheChangesOfARunningInstance(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("prov", labTopology)
	composeRuns := u.stub.upCalls
	changed := labTopology + "    parties: [{hint: bob}]\n"

	code, rec := u.apply(&TopologyApplyOptions{Name: "prov", Topology: labInput(changed)})
	if code != ExitSuccess {
		t.Fatalf("apply = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	if !slices.Equal(rec.started, []Step{StepAcquireLock, StepLoadTopology, StepPlan, StepProvision, StepVerify}) || rec.finished[StepPlan] != "changes: provision" {
		t.Fatalf("steps %v, plan %q", rec.started, rec.finished[StepPlan])
	}
	if out := rec.out.String(); !strings.Contains(out, "Applying 1 change to prov:\n  provision  validators.beta.parties.bob: adds party bob\n") || !strings.Contains(out, "Provisioned the topology: ") || rec.done != "Applied the topology to prov and verified it" {
		t.Fatalf("output %q, done %q", out, rec.done)
	}
	if !u.prov.node("beta").parties["bob::beta"] || u.stub.upCalls != composeRuns {
		t.Fatalf("bob on beta: %v; compose runs %d, want %d", u.prov.node("beta").parties, u.stub.upCalls, composeRuns)
	}
	saved := savedPlanFor(t, "prov")
	state, _ := registry.Read("prov")
	if len(saved.Parties) != 1 || state.Topology.Digest != saved.Digest || state.Topology.Applied != saved.Digest || state.Status != registry.StatusRunning {
		t.Fatalf("baseline %+v, registry %+v", saved.Parties, state.Topology)
	}
	if export, err := ExportTopology("prov"); err != nil || export.YAML != changed || export.Basis != "saved" {
		t.Fatalf("export %+v, %v", export, err)
	}

	code, rec = u.apply(&TopologyApplyOptions{Name: "prov", Phase: "funding"})
	if code != ExitSuccess || rec.finished[StepPlan] != "changes: none" {
		t.Fatalf("re-apply the saved file, funding only = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if !strings.HasPrefix(rec.out.String(), "Running the funding phase of the topology applied to prov again.\n") || rec.done != "Ran the funding phase on prov and verified it against the topology" {
		t.Fatalf("output %q, done %q", rec.out.String(), rec.done)
	}
	if got := readProvisionReport(t, "prov").Phases; len(got) != 1 || got[0].Name != "funding" {
		t.Fatalf("phases %+v", got)
	}
}

func TestRunTopologyApply_RefusesWhatItCannotApply(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("lab", labTopology)
	plain := registry.NewState("plain", "0.10.2")
	plain.Status = registry.StatusRunning
	if err := registry.Write(plain); err != nil {
		t.Fatal(err)
	}
	before := savedPlanFor(t, "lab").Digest
	for _, tc := range []struct {
		name string
		opts TopologyApplyOptions
		step Step
		says []string
	}{
		{"restart", TopologyApplyOptions{Name: "lab", Topology: labInput(labTopology + "  - name: gamma\n")}, StepPlan, []string{"restart  validators.gamma", "localnet up lab -f /lab/localnet.yaml --apply-restart"}},
		{"recreate", TopologyApplyOptions{Name: "lab", Topology: labInput(strings.Replace(labTopology, "  - name: beta\n", "", 1))}, StepPlan, []string{"recreate  validators.beta", "--recreate`, which deletes its ledger data"}},
		{"phase with changes", TopologyApplyOptions{Name: "lab", Phase: "funding", Topology: labInput(labTopology + "    parties: [{hint: bob}]\n")}, StepPlan, []string{"--phase re-runs one phase", "without --phase first"}},
		{"unknown phase", TopologyApplyOptions{Name: "lab", Phase: "minting"}, StepLoadTopology, []string{"parties, users, wallets, funding, packages, vetting"}},
		{"plain", TopologyApplyOptions{Name: "plain"}, StepLoadTopology, []string{"localnet up plain -f <file>"}},
		{"missing", TopologyApplyOptions{Name: "nope"}, StepLoadTopology, []string{"localnet up nope -f <file>"}},
	} {
		code, rec := u.apply(&tc.opts)
		if code != ExitUserError || rec.failed != tc.step {
			t.Errorf("%s: apply = %d at %s: %s", tc.name, code, rec.failed, rec.cause)
			continue
		}
		for _, want := range tc.says {
			if !strings.Contains(rec.summary+" "+rec.cause, want) {
				t.Errorf("%s: %q %q lacks %q", tc.name, rec.summary, rec.cause, want)
			}
		}
	}
	if savedPlanFor(t, "lab").Digest != before {
		t.Fatal("a refused apply advanced the baseline")
	}

	stopped(t, "lab")
	if code, rec := u.apply(&TopologyApplyOptions{Name: "lab"}); code != ExitUserError || !strings.Contains(rec.cause, "localnet start lab") {
		t.Fatalf("apply to a stopped instance = %d: %s", code, rec.cause)
	}
}

func TestRunUp_ApplyRestartRecreatesTheContainersAndKeepsTheVolumes(t *testing.T) {
	u := newTopologyUp(t)
	state := u.mustUp("grow", labTopology)
	alphaSlot := nodeNamed(savedPlanFor(t, "grow"), "alpha").Slot
	stubProjectContainers(t, "canton")
	var stopped, removed []string
	prevStop, prevRemove := stopProjectContainers, removeProject
	t.Cleanup(func() { stopProjectContainers, removeProject = prevStop, prevRemove })
	stopProjectContainers = func(_ context.Context, p string) error { stopped = append(stopped, p); return nil }
	removeProject = func(_ context.Context, p string) error { removed = append(removed, p); return nil }

	grown := labTopology + "  - name: gamma\n"
	if code, rec := u.up("grow", grown); code != ExitUserError || !strings.Contains(rec.cause, "only with --apply-restart") {
		t.Fatalf("restart-class change without the flag = %d: %s", code, rec.cause)
	}

	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "grow", ApplyRestart: true, Topology: labInput(grown)})
	if code != ExitSuccess {
		t.Fatalf("--apply-restart = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if !slices.Equal(stopped, []string{state.ComposeProject}) || removed != nil || u.stub.upCalls != 1 {
		t.Fatalf("stopped %v removed %v compose ups %d", stopped, removed, u.stub.upCalls)
	}
	if nodeNamed(savedPlanFor(t, "grow"), "gamma").Name != "gamma" || nodeNamed(savedPlanFor(t, "grow"), "alpha").Slot != alphaSlot {
		t.Fatal("gamma is not in the applied plan, or alpha moved to another slot")
	}
}

func TestRunUp_RecreateRemovesTheVolumesFirst(t *testing.T) {
	u := newTopologyUp(t)
	state := u.mustUp("shrink", labTopology)
	var removed []string
	prev := removeProject
	t.Cleanup(func() { removeProject = prev })
	removeProject = func(_ context.Context, p string) error { removed = append(removed, p); return nil }

	shrunk := strings.Replace(labTopology, "  - name: beta\n", "", 1)
	if code, rec := u.up("shrink", shrunk); code != ExitUserError || !strings.Contains(rec.cause, "only with --recreate") {
		t.Fatalf("recreate-class change without the flag = %d: %s", code, rec.cause)
	}
	if removed != nil {
		t.Fatal("removed the volumes without --recreate")
	}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "shrink", Recreate: true, Topology: labInput(shrunk)}); code != ExitSuccess {
		t.Fatalf("--recreate = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if !slices.Equal(removed, []string{state.ComposeProject}) || !slices.ContainsFunc(rec.warnings, func(w string) bool { return strings.Contains(w, "including its ledger data") }) {
		t.Fatalf("removed %v, warnings %v", removed, rec.warnings)
	}
	if nodeNamed(savedPlanFor(t, "shrink"), "beta").Name != "" {
		t.Fatal("beta is still in the applied plan")
	}

	for _, opts := range []*UpOptions{
		{Name: "shrink", Recreate: true, ApplyRestart: true},
		{Name: "fresh", Recreate: true},
	} {
		rec := &upRecorder{}
		if code := u.run(rec, opts); code != ExitUserError || !strings.Contains(rec.cause, "--apply-restart and --recreate") {
			t.Errorf("%+v: %d %s", opts, code, rec.cause)
		}
	}
}

func TestRunUp_IgnoreRemoteStartsTheFileHere(t *testing.T) {
	u := newTopologyUp(t)
	remote := "remote: {host: vps.example.com, user: ops}\n" + labTopology
	ignored := func(rec *upRecorder) bool {
		return slices.ContainsFunc(rec.warnings, func(w string) bool { return strings.Contains(w, "ignoring the remote block for vps.example.com") })
	}
	refused := func(code int, rec *upRecorder) bool {
		return code == ExitUserError && rec.failed == StepLoadTopology && strings.Contains(rec.cause, "up runs a LocalNet on this machine only, not on vps.example.com")
	}

	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "host", Topology: labInput(remote)}); !refused(code, rec) {
		t.Fatalf("a new instance from a remote file = %d at %s: %s", code, rec.failed, rec.cause)
	}
	rec = &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "host", IgnoreRemote: true, Topology: labInput(remote)}); code != ExitSuccess || !ignored(rec) {
		t.Fatalf("--ignore-remote = %d at %s: %s; warnings %v", code, rec.failed, rec.cause, rec.warnings)
	}

	stopped(t, "host")
	code, rec, out := u.start(&StartOptions{Name: "host"}, false)
	if code != ExitSuccess || ignored(rec) {
		t.Fatalf("start replays the saved remote file = %d at %s: %s %s; warnings %v", code, rec.failed, rec.cause, out, rec.warnings)
	}
	code, rec = u.apply(&TopologyApplyOptions{Name: "host", Topology: labInput(remote + "    parties: [{hint: bob}]\n")})
	if code != ExitSuccess || !u.prov.node("beta").parties["bob::beta"] {
		t.Fatalf("apply to the instance on its remote host = %d at %s: %s", code, rec.failed, rec.cause)
	}
	warnsRemote := func(instance string) bool {
		return slices.ContainsFunc(TopologyPlanReport([]byte(remote), instance, nil, topology.DamlProject{}).Issues, func(i types.TopologyIssue) bool { return i.Code == topology.CodeRemote })
	}
	if warnsRemote("host") || !warnsRemote("elsewhere") {
		t.Fatalf("remote warning: on its host %v, for a new instance %v", warnsRemote("host"), warnsRemote("elsewhere"))
	}

	u.mustUp("lab", labTopology)
	rec = &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Topology: labInput(remote)}); !refused(code, rec) {
		t.Fatalf("a remote file on an instance of this machine = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if code, rec := u.apply(&TopologyApplyOptions{Name: "lab", Topology: labInput(remote)}); !refused(code, rec) {
		t.Fatalf("apply of a remote file to an instance of this machine = %d at %s: %s", code, rec.failed, rec.cause)
	}
}

func TestExportTopology_WritesTheImplicitFileOfAPlainInstance(t *testing.T) {
	seedRunningInstance(t, "demo")
	export, err := ExportTopology("demo")
	if err != nil || export.Basis != "inferred" || !strings.HasPrefix(export.YAML, "version: 1\nname: demo\nspliceVersion: 0.6.4\n") {
		t.Fatalf("export %+v, %v", export, err)
	}
	if _, err := ExportTopology("nope"); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("missing instance err %v", err)
	}
}
