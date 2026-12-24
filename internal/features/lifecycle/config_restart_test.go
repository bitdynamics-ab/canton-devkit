package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const grownLab = labConfig + "  - name: gamma\n"

var shrunkLab = strings.Replace(labConfig, "  - name: beta\n", "", 1)

type projectCalls struct {
	stopped, removed []string
	during           func() error
}

func (c *projectCalls) take() error {
	if c.during == nil {
		return nil
	}
	return c.during()
}

func recordProjectCalls(t *testing.T) *projectCalls {
	t.Helper()
	calls := &projectCalls{}
	prevStop, prevRemove := stopProjectContainers, removeProject
	t.Cleanup(func() { stopProjectContainers, removeProject = prevStop, prevRemove })
	stopProjectContainers = func(_ context.Context, p string) error {
		calls.stopped = append(calls.stopped, p)
		return calls.take()
	}
	removeProject = func(_ context.Context, p string) error {
		calls.removed = append(calls.removed, p)
		return calls.take()
	}
	return calls
}

func (u *configUp) mustRun(opts *UpOptions) *upRecorder {
	u.t.Helper()
	rec := &upRecorder{}
	if code := u.run(rec, opts); code != exitcode.ExitSuccess {
		u.t.Fatalf("RunUp = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	return rec
}

func seedAliases(t *testing.T, name string) {
	t.Helper()
	s := readState(t, name)
	s.Identity = "ci-main"
	s.Parties = map[string]registry.PartyRef{"alice": {Alias: "alice", PartyID: "alice::1", Role: "alpha"}}
	s.Tokens = map[string]registry.TokenRef{"DEMO": {Symbol: "DEMO", IssuerParty: "alice::1"}}
	s.ImageDigests = map[string]string{"canton": "sha256:old"}
	s.Credentials = map[string]registry.Credential{"alpha": {}}
	s.RecreateContainers, s.SynchronizersBootstrapped = true, true
	writeState(t, s)
}

func TestRunUp_ApplyRestartReplacesTheContainersAndKeepsTheLedger(t *testing.T) {
	u := newConfigUp(t)
	project := u.mustUp("grow", labConfig).ComposeProject
	alpha := nodeNamed(savedPlanFor(t, "grow"), "alpha")
	seedAliases(t, "grow")
	stubProjectContainers(t, "canton")
	calls := recordProjectCalls(t)

	rec := u.mustRun(&UpOptions{Name: "grow", ApplyRestart: true, Config: labInput(grownLab)})
	if !slices.Equal(calls.stopped, []string{project}) || calls.removed != nil || u.stub.upCalls != 1 {
		t.Errorf("stopped %v, removed %v, compose ups %d", calls.stopped, calls.removed, u.stub.upCalls)
	}
	if !rec.warnedOf(`--apply-restart replaces the containers of "grow"; stopping its containers before starting again (volumes are kept)`) {
		t.Errorf("warnings %q", rec.warnings)
	}
	plan := savedPlanFor(t, "grow")
	if nodeNamed(plan, "gamma").Name != "gamma" || nodeNamed(plan, "alpha").Slot != alpha.Slot || nodeNamed(plan, "alpha").Ports != alpha.Ports {
		t.Errorf("nodes %+v; want gamma added and alpha where it was", plan.Nodes)
	}
	s := readState(t, "grow")
	if s.Identity != "ci-main" || s.Parties["alice"].PartyID != "alice::1" || s.Tokens["DEMO"].Symbol != "DEMO" {
		t.Errorf("identity %q, parties %v, tokens %v; --apply-restart keeps them", s.Identity, s.Parties, s.Tokens)
	}
	if s.Status != registry.StatusRunning || s.Topology.Applied != plan.Digest || s.Topology.ApplyPending {
		t.Error(appliedPlan(s))
	}
}

func TestRunUp_ApplyRestartRefusesWhatNeedsANewLedger(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	stubProjectContainers(t, "canton")
	calls := recordProjectCalls(t)
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(shrunkLab)})
	if code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, "only with --recreate, which deletes the ledger data") {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if calls.stopped != nil || calls.removed != nil || readState(t, "lab").Status != registry.StatusRunning {
		t.Errorf("a refused change touched the instance: %+v", calls)
	}
}

func TestRunUp_ARunningInstanceIsStillRefusedWithoutAFlag(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	stubProjectContainers(t, "canton")
	calls := recordProjectCalls(t)
	code, rec := u.up("lab", labConfig)
	if code != exitcode.ExitUserError || !strings.Contains(rec.summary, "is already running") || calls.stopped != nil {
		t.Fatalf("RunUp = %d: %s; stopped %v", code, rec.summary, calls.stopped)
	}
}

func TestRunUp_TheNextUpFinishesAFailedApplyRestart(t *testing.T) {
	for _, retry := range []string{"up", "start"} {
		t.Run(retry, func(t *testing.T) {
			u := newConfigUp(t)
			u.mustUp("lab", labConfig)
			before := savedPlanFor(t, "lab").Digest
			u.upErr = errors.New("compose up failed")
			if code := u.run(&upRecorder{}, &UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(grownLab)}); code != exitcode.ExitRuntimeFailure {
				t.Fatalf("--apply-restart = %d", code)
			}
			if s := readState(t, "lab"); s.Topology.Applied != before || !s.Topology.ApplyPending || savedPlanFor(t, "lab").Digest != before {
				t.Fatalf("after the failure: %s", appliedPlan(s))
			}
			u.upErr = nil
			if code, rec := u.up("lab", grownLab+"  - name: delta\n"); code != exitcode.ExitUserError || !strings.Contains(rec.cause, "--apply-restart") {
				t.Fatalf("another validator without the flag = %d: %s", code, rec.cause)
			}
			if retry == "up" {
				u.mustRun(&UpOptions{Name: "lab"})
			} else if code, rec, out := u.start("lab", true); code != exitcode.ExitSuccess {
				t.Fatalf("start = %d at %s: %s %s", code, rec.failed, rec.cause, out)
			}
			if s := readState(t, "lab"); nodeNamed(savedPlanFor(t, "lab"), "gamma").Name == "" || s.Topology.ApplyPending {
				t.Errorf("the retry did not finish the change: %s", appliedPlan(s))
			}
		})
	}
}

func TestRunUp_RecreateRemovesTheLedgerAndWhatWasSavedAboutIt(t *testing.T) {
	u := newConfigUp(t)
	project := u.mustUp("lab", provisionedLab).ComposeProject
	seedAliases(t, "lab")
	stubProjectContainers(t, "canton")
	calls := recordProjectCalls(t)

	rec := u.mustRun(&UpOptions{Name: "lab", Recreate: true, Config: labInput(shrunkLab)})
	if !slices.Equal(calls.removed, []string{project}) || calls.stopped != nil {
		t.Errorf("removed %v, stopped %v", calls.removed, calls.stopped)
	}
	if !rec.warnedOf(`--recreate removes the containers and volumes of "lab", including its ledger data`) || rec.warnedOf("image digest") {
		t.Errorf("warnings %q", rec.warnings)
	}
	if rec.finished[progress.StepPlan] != "1 generated validators · 0 dedicated synchronizers · changes: recreate" {
		t.Errorf("plan detail %q", rec.finished[progress.StepPlan])
	}
	s, plan := readState(t, "lab"), savedPlanFor(t, "lab")
	if s.Identity != "" || len(s.Parties) != 0 || len(s.Tokens) != 0 || len(s.ImageDigests) != 0 {
		t.Errorf("identity %q, parties %v, tokens %v, digests %v; --recreate drops them", s.Identity, s.Parties, s.Tokens, s.ImageDigests)
	}
	if nodeNamed(plan, "beta").Name != "" || s.Topology.Applied != plan.Digest || s.Topology.ApplyPending {
		t.Errorf("nodes %+v, %s", plan.Nodes, appliedPlan(s))
	}
	if _, err := os.Stat(filepath.Join(configDir("lab"), localnetconfig.ProvisionFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the report of the old ledger is still there: %v", err)
	}
}

func TestRunUp_AFailedRecreateIsAFirstUpThatNeverFinished(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", provisionedLab)
	seedAliases(t, "lab")
	recordProjectCalls(t)
	u.upErr = errors.New("compose up failed")
	if code := u.run(&upRecorder{}, &UpOptions{Name: "lab", Recreate: true, Config: labInput(shrunkLab)}); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("--recreate = %d", code)
	}
	s := readState(t, "lab")
	if plan, err := localnetconfig.SavedPlan(s); plan != nil || err != nil || s.Topology.Applied != "" || len(s.Parties) != 0 {
		t.Fatalf("saved plan %v (%v), %s, parties %v", plan, err, appliedPlan(s), s.Parties)
	}
	if last, err := localnetconfig.LastVerify(s); last != nil || err != nil {
		t.Errorf("the verify of the old ledger is still there: %+v, %v", last, err)
	}
	if len(s.ImageDigests)+len(s.Credentials) != 0 || s.RecreateContainers || s.SynchronizersBootstrapped {
		t.Errorf("the record still describes the old containers: digests %v, credentials %v, recreate %v, bootstrapped %v", s.ImageDigests, s.Credentials, s.RecreateContainers, s.SynchronizersBootstrapped)
	}
	u.upErr = nil
	u.mustRun(&UpOptions{Name: "lab"})
	if plan := savedPlanFor(t, "lab"); nodeNamed(plan, "beta").Name != "" {
		t.Errorf("nodes %+v", plan.Nodes)
	}
}

type takeDown struct {
	what    string
	opts    func() *UpOptions
	fail    func(*configUp) error
	code    int
	status  registry.Status
	summary string
}

func takeDowns(opts func() *UpOptions) []takeDown {
	return []takeDown{
		{"fails", opts, func(*configUp) error { return errors.New("volume is in use") }, exitcode.ExitRuntimeFailure, registry.StatusFailed, `the containers`},
		{"is interrupted", opts, func(u *configUp) error { u.cancel(); return context.Canceled }, exitcode.ExitTimeout, registry.StatusPartial, "Interrupted while taking the instance down"},
	}
}

func (u *configUp) failTakeDown(calls *projectCalls, tc takeDown, during registry.Status) *registry.State {
	u.t.Helper()
	var seen registry.Status
	calls.during = func() error { seen = readState(u.t, "lab").Status; return tc.fail(u) }
	rec := &upRecorder{}
	if code := u.run(rec, tc.opts()); code != tc.code || rec.failed != progress.StepPersistState || !strings.Contains(rec.summary, tc.summary) {
		u.t.Fatalf("RunUp = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	calls.during = nil
	s := readState(u.t, "lab")
	if seen != during || s.Status != tc.status {
		u.t.Errorf("the record says %s while the instance is taken down and %s after it, want %s and %s", seen, s.Status, during, tc.status)
	}
	if err := RefuseApply("lab", applyOptions{}); progress.CodeOf(err) != ErrCodeNotRunning || !strings.Contains(err.Error(), "`canton-devkit localnet up lab`") {
		u.t.Errorf("config apply is refused with %v", err)
	}
	return s
}

func TestRunUp_AnApplyRestartThatCannotStopTheInstanceDoesNotLeaveItRunning(t *testing.T) {
	for _, tc := range takeDowns(func() *UpOptions {
		return &UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(grownLab)}
	}) {
		t.Run(tc.what, func(t *testing.T) {
			u := newConfigUp(t)
			u.mustUp("lab", labConfig)
			seedAliases(t, "lab")
			before := savedPlanFor(t, "lab").Digest
			stubProjectContainers(t, "canton")
			calls := recordProjectCalls(t)

			s := u.failTakeDown(calls, tc, registry.StatusStopping)
			if s.Topology.Digest != before || s.Topology.Applied != before || s.Topology.ApplyPending || savedCopy(t, "lab") != labConfig || len(s.Parties) != 1 {
				t.Errorf("the change is recorded although it did not start: %s, parties %v", appliedPlan(s), s.Parties)
			}

			stubProjectContainers(t)
			if code, rec, out := u.start("lab", false); code != exitcode.ExitSuccess || !slices.Contains(rec.started, progress.StepStartServices) {
				t.Fatalf("start = %d, steps %v: %s", code, rec.started, out)
			}
			if s := readState(t, "lab"); s.Status != registry.StatusRunning || s.Topology.Digest != before || len(s.Parties) != 1 {
				t.Errorf("%s, parties %v", appliedPlan(s), s.Parties)
			}
		})
	}
}

func TestRunUp_ApplyRestartNeedsToKnowWhatRuns(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	calls := recordProjectCalls(t)
	stubProjectContainers(t)
	listProjectContainers = func(context.Context, string) ([]containers.Info, error) {
		return nil, errors.New("cannot connect to the Docker daemon")
	}
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(grownLab)})
	if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepPersistState || !strings.Contains(rec.cause, "cannot connect to the Docker daemon") {
		t.Fatalf("RunUp = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	if calls.stopped != nil || u.stub.upCalls != 0 || readState(t, "lab").Status != registry.StatusRunning {
		t.Errorf("stopped %v, %d compose ups, status %s", calls.stopped, u.stub.upCalls, readState(t, "lab").Status)
	}
}

func TestRunUp_TheNextUpFinishesTheRemovalOfARecreate(t *testing.T) {
	for _, tc := range takeDowns(func() *UpOptions {
		return &UpOptions{Name: "lab", Recreate: true, Config: labInput(shrunkLab)}
	}) {
		for _, retry := range []string{"up", "start"} {
			t.Run(tc.what+" and "+retry+" follows", func(t *testing.T) {
				u := newConfigUp(t)
				project := u.mustUp("lab", provisionedLab).ComposeProject
				seedAliases(t, "lab")
				ports := readState(t, "lab").Ports
				stubProjectContainers(t, "canton")
				calls := recordProjectCalls(t)

				s := u.failTakeDown(calls, tc, registry.StatusCreating)
				if s.Identity != "" || len(s.Parties)+len(s.Tokens)+len(s.Credentials)+len(s.ImageDigests) != 0 || s.Topology.Applied != "" {
					t.Errorf("the record still claims what the old ledger held: identity %q, parties %v, tokens %v, %s", s.Identity, s.Parties, s.Tokens, appliedPlan(s))
				}
				if s.Ports["postgres"] != ports["postgres"] {
					t.Errorf("forgot the published ports: %v", s.Ports)
				}

				prev := reconcileContainersList
				t.Cleanup(func() { reconcileContainersList = prev; resetCantonPortsCache() })
				reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) { return healthyCoreContainers(), nil }
				ReconcileOne(context.Background(), "lab")
				if s := readState(t, "lab"); s.Status != registry.StatusPartial {
					t.Errorf("reconciled to %s, want partial", s.Status)
				}

				u.prov.nodes = map[string]*fakeNode{}
				rec := &upRecorder{}
				if retry == "up" {
					rec = u.mustRun(&UpOptions{Name: "lab"})
				} else if code, started, out := u.start("lab", true); code != exitcode.ExitSuccess {
					t.Fatalf("start = %d at %s: %s %s", code, started.failed, started.cause, out)
				} else {
					rec = started
				}
				if !slices.Equal(calls.removed, []string{project, project}) || calls.stopped != nil {
					t.Errorf("removed %v, stopped %v; want the removal finished first", calls.removed, calls.stopped)
				}
				if !rec.warnedOf(`the last --recreate did not finish; removing the containers and volumes of "lab", including its ledger data`) {
					t.Errorf("warnings %q", rec.warnings)
				}
				s, plan := readState(t, "lab"), savedPlanFor(t, "lab")
				if s.Status != registry.StatusRunning || s.RemovalPending || len(s.Parties)+len(s.Tokens) != 0 || nodeNamed(plan, "beta").Name != "" {
					t.Errorf("%s, removal pending %v, parties %v, tokens %v, nodes %+v", appliedPlan(s), s.RemovalPending, s.Parties, s.Tokens, plan.Nodes)
				}
				calls.removed = nil
				u.mustRun(&UpOptions{Name: "lab", ApplyRestart: true})
				if calls.removed != nil {
					t.Error("a later up removed the new ledger")
				}
			})
		}
	}
}

func rendered(t *testing.T, name, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(configDir(name), filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunUp_AFailedRecreateAndTheUpAfterItUseTheSamePorts(t *testing.T) {
	const both = "dedicatedSynchronizers: {one: {}, two: {}}\n" + labConfig + `    synchronizers: [{name: two}]
    parties: [{hint: issuer}]
    users: [{id: issuer-app}]
`
	shrunk := strings.NewReplacer("one: {}, ", "", "  - name: alpha\n", "").Replace(both)
	u := newConfigUp(t)
	u.mustUp("lab", both)
	recordProjectCalls(t)
	u.prov.nodes = map[string]*fakeNode{}
	u.prov.node("beta").userErr = status.Error(codes.InvalidArgument, "USER_ID_INVALID")
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Recreate: true, Config: labInput(shrunk)}); code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision {
		t.Fatalf("--recreate = %d at %s: %s", code, rec.failed, rec.cause)
	}
	first := rendered(t, "lab", render.CantonConf)
	if want := fmt.Sprintf("port = %d", localnetconfig.SyncPortsFor(1).SequencerPublic); !strings.Contains(first, want) {
		t.Errorf("a new ledger does not number its synchronizers from the start; no %q in\n%s", want, first)
	}
	u.prov.node("beta").userErr = nil
	u.mustRun(&UpOptions{Name: "lab"})
	if again := rendered(t, "lab", render.CantonConf); again != first {
		t.Errorf("the retry moved the ports of nodes that are already connected:\n%s\nwas\n%s", again, first)
	}
}

func TestRunUp_RecreateReplacesAnInstanceWithoutAUsablePlan(t *testing.T) {
	for name, damage := range map[string]func(string) error{
		"lost":       os.Remove,
		"unreadable": func(path string) error { return os.WriteFile(path, []byte("{"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			u := newConfigUp(t)
			u.mustUp("lab", labConfig)
			recordProjectCalls(t)
			if err := damage(filepath.Join(configDir("lab"), localnetconfig.PlanFile)); err != nil {
				t.Fatal(err)
			}
			rec := &upRecorder{}
			if code := u.run(rec, &UpOptions{Name: "lab", ApplyRestart: true}); code == exitcode.ExitSuccess || !strings.Contains(rec.cause, "`localnet up lab --recreate`") {
				t.Fatalf("--apply-restart = %d: %s", code, rec.cause)
			}
			u.mustRun(&UpOptions{Name: "lab", Recreate: true})
			savedPlanFor(t, "lab")
		})
	}
}

func TestRunUp_RecreateNeedsTheSourceOfAProvisionedPackage(t *testing.T) {
	u := newConfigUp(t)
	dir, file := packagedLabDir(t)
	u.mustRun(&UpOptions{Name: "lab", Config: readFileInput(t, file)})
	calls := recordProjectCalls(t)
	moveAway(t, dir)
	u.mustRun(&UpOptions{Name: "lab"})
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Recreate: true}); code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig || !strings.Contains(rec.cause, "not found") {
		t.Fatalf("--recreate = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if calls.removed != nil {
		t.Error("removed the ledger although the packages cannot be uploaded to a new one")
	}
}

func TestRunUp_AFlagChangesAPlainInstance(t *testing.T) {
	builtin, err := localnetconfig.BuiltinYAML(registry.TopologyProfileDefault)
	if err != nil {
		t.Fatal(err)
	}
	grown := strings.Replace(string(builtin), "validators:\n", "validators:\n  - name: alpha\n", 1)

	t.Run("apply-restart", func(t *testing.T) {
		u := newConfigUp(t)
		seedPlainInstance(t, "plain")
		calls := recordProjectCalls(t)
		if code, rec := u.up("plain", grown); code != exitcode.ExitUserError || !strings.Contains(rec.cause, "with --apply-restart, which keeps the ledger data, or with --recreate") {
			t.Fatalf("without a flag = %d: %s", code, rec.cause)
		}
		u.upErr = errors.New("compose up failed")
		opts := func() *UpOptions { return &UpOptions{Name: "plain", ApplyRestart: true, Config: labInput(grown)} }
		if code := u.run(&upRecorder{}, opts()); code != exitcode.ExitRuntimeFailure {
			t.Fatalf("--apply-restart = %d", code)
		}
		u.upErr = nil
		if code, rec := u.up("plain", labConfig); code != exitcode.ExitUserError || !strings.Contains(rec.cause, "recreate  validators.app-user") {
			t.Fatalf("a failed change forgot what the instance runs: %d: %s", code, rec.cause)
		}
		u.mustRun(opts())
		if calls.removed != nil || nodeNamed(savedPlanFor(t, "plain"), "alpha").Name == "" {
			t.Errorf("removed %v, nodes %+v", calls.removed, savedPlanFor(t, "plain").Nodes)
		}
	})
	t.Run("recreate", func(t *testing.T) {
		u := newConfigUp(t)
		seedPlainInstance(t, "plain")
		calls := recordProjectCalls(t)
		u.mustRun(&UpOptions{Name: "plain", Recreate: true, Config: labInput(labConfig)})
		if !slices.Equal(calls.removed, []string{"canton-plain"}) || nodeNamed(savedPlanFor(t, "plain"), "app-user").Name != "" {
			t.Errorf("removed %v, nodes %+v", calls.removed, savedPlanFor(t, "plain").Nodes)
		}
	})
}

func TestRunUp_RefusesTheFlagsThatHaveNothingToApply(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	seedPlainInstance(t, "plain")
	calls := recordProjectCalls(t)
	for _, tc := range []struct {
		opts UpOptions
		want string
	}{
		{UpOptions{Name: "lab", Recreate: true, ApplyRestart: true}, "exclude each other"},
		{UpOptions{Name: "plain", Recreate: true}, "pass the file with --file"},
		{UpOptions{Name: "fresh", ApplyRestart: true}, "pass the file with --file"},
	} {
		rec := &upRecorder{}
		if code := u.run(rec, &tc.opts); code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig || !strings.Contains(rec.cause, tc.want) {
			t.Errorf("%s: RunUp = %d at %s: %s", tc.opts.command(), code, rec.failed, rec.cause)
		}
	}
	s := readState(t, "lab")
	s.RestorePending = true
	writeState(t, s)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Recreate: true}); code != exitcode.ExitUserError || !strings.Contains(rec.summary, "not loaded completely from the snapshot") {
		t.Errorf("--recreate of a half-loaded snapshot = %d: %s", code, rec.summary)
	}
	if calls.removed != nil {
		t.Errorf("removed %v", calls.removed)
	}
}
