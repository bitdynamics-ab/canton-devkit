package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newFailedConfigUp(t *testing.T, name string) *configUp {
	t.Helper()
	u := newConfigUp(t)
	u.upErr = errors.New("compose up failed")
	if code, rec := u.up(name, labConfig); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("first up = %d at %s: %s", code, rec.failed, rec.cause)
	}
	u.upErr = nil
	return u
}

func healthyCoreContainers() []ContainerHealth {
	var out []ContainerHealth
	for _, service := range CoreServicesFor(configTag) {
		out = append(out, ContainerHealth{Service: service, State: "running", Health: "healthy"})
	}
	return out
}

func TestReconcileOne_AConfigInstanceIsNotRunningBeforeAnUpFinished(t *testing.T) {
	newFailedConfigUp(t, "lab")
	resetCantonPortsCache()
	prev := reconcileContainersList
	t.Cleanup(func() { reconcileContainersList = prev; resetCantonPortsCache() })
	reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) { return healthyCoreContainers(), nil }

	ReconcileOne(context.Background(), "lab")

	if s := readState(t, "lab"); s.Status != registry.StatusPartial {
		t.Errorf("status = %s, want partial: no up saved a plan", s.Status)
	}
}

func TestRunStart_FinishesTheUpOfAConfigInstance(t *testing.T) {
	u := newFailedConfigUp(t, "lab")

	code, rec, out := u.start("lab", true)
	if code != exitcode.ExitSuccess || u.stub.upCalls != 1 || !slices.Contains(rec.started, progress.StepLoadConfig) {
		t.Fatalf("start = %d, steps %v: %s", code, rec.started, out)
	}
	if want := "the last up of \"lab\" with its LocalNet config did not finish"; !strings.Contains(out, want) {
		t.Errorf("start says %q, want %q", out, want)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusRunning || s.Topology.Applied != savedPlanFor(t, "lab").Digest {
		t.Fatalf("status %s, applied %q", s.Status, s.Topology.Applied)
	}

	markStopped(t, "lab")
	other := strings.Replace(labConfig, "  - name: alpha\n  - name: beta\n", "  - name: gamma\n", 1)
	if code, rec := u.up("lab", other); code != exitcode.ExitUserError || rec.failed != progress.StepPlan {
		t.Errorf("up with another file = %d at %s, want a refusal", code, rec.failed)
	}
}

func TestRunRestart_RefusesAConfigInstanceBeforeAnUpFinished(t *testing.T) {
	newFailedConfigUp(t, "lab")
	called := false
	var out, errw bytes.Buffer
	code := RunRestart(context.Background(), &out, &errw, &RestartOptions{Name: "lab", NewRunner: okRestarter(&called, nil)})
	if code != exitcode.ExitUserError || called || !strings.Contains(errw.String(), "Run `localnet up lab`") {
		t.Errorf("restart = %d, restarted %v: %s", code, called, errw.String())
	}
	if s := readState(t, "lab"); s.Status != registry.StatusFailed {
		t.Errorf("status = %s", s.Status)
	}
}

func TestStartOverHTTP_FinishesTheUpOfAConfigInstance(t *testing.T) {
	newFailedConfigUp(t, "lab")
	srv := stopStartMux(t)
	upOpts := stubStartPath(t, []containers.Info{{Service: "canton", State: "exited"}})
	resp, err := http.Post(srv.URL+"/api/instances/lab/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("start = %d, want 202 for a full up", resp.StatusCode)
	}
	if opts := nextUp(t, upOpts); opts.Name != "lab" {
		t.Errorf("up opts = %+v", opts)
	}
	waitJobsDrain(t, 5*time.Second)
}

func TestRunUp_AFailedUpKeepsWhatAPlainInstanceIs(t *testing.T) {
	u := newConfigUp(t)
	seedPlainInstance(t, "plain")
	data, err := localnetconfig.BuiltinYAML(registry.TopologyProfileDefault)
	if err != nil {
		t.Fatal(err)
	}
	u.upErr = errors.New("compose up failed")
	if code, rec := u.up("plain", string(data)); code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepStartServices {
		t.Fatalf("up = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if s := readState(t, "plain"); s.Status != registry.StatusFailed || s.Topology.Applied != savedPlanFor(t, "plain").Digest {
		t.Errorf("status %s, applied %q, saved %s", s.Status, s.Topology.Applied, savedPlanFor(t, "plain").Digest)
	}
	u.upErr = nil
	if code, rec := u.up("plain", labConfig); code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, "validators.app-user") {
		t.Fatalf("up with another file = %d at %s: %s", code, rec.failed, rec.cause)
	}
	u.mustUp("plain", string(data))
}

const (
	pairLab    = "version: 1\nspliceVersion: 0.10.2\ndedicatedSynchronizers: {app-synchronizer: {}}\nvalidators:\n  - name: app-provider\n    synchronizers: [{name: app-synchronizer}]\n  - name: app-user\n    synchronizers: [{name: app-synchronizer}]\n"
	brokenUser = "    users: [{id: broken}]\n"
)

func (u *configUp) failApplyRestart(name, yaml string) {
	u.t.Helper()
	u.prov.node("app-user").userErr = status.Error(codes.InvalidArgument, "USER_ID_INVALID")
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: name, ApplyRestart: true, Config: labInput(yaml + brokenUser)}); code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision {
		u.t.Fatalf("--apply-restart = %d at %s: %s", code, rec.failed, rec.cause)
	}
	u.prov.node("app-user").userErr = nil
}

func TestRunUp_ResetsThePriorityOfAnUnfinishedUp(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", pairLab)
	if !savedPlanFor(t, "lab").UpstreamEquivalent {
		t.Fatal("the fixture must need no script of its own")
	}
	u.failApplyRestart("lab", strings.Replace(pairLab, "{name: app-synchronizer}", "{name: app-synchronizer, priority: 5}", 1))

	code, rec := u.up("lab", pairLab)
	if code != exitcode.ExitUserError || rec.failed != progress.StepPlan {
		t.Fatalf("the old file without a flag = %d at %s: %s", code, rec.failed, rec.cause)
	}
	for _, want := range []string{
		"restart  validators.app-provider.synchronizers.app-synchronizer.priority: changes a connection priority, which an up that did not finish declared",
		"undo them in the file, or run up without --file to finish the last change",
	} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("refusal %q lacks %q", rec.cause, want)
		}
	}
	if r := planReportFor(pairLab, "lab"); r.Changes.Class != localnetconfig.ChangeRestart {
		t.Errorf("config plan says %+v, up refuses", r.Changes)
	}

	const reset = `app-provider` + "`" + `.synchronizers.modify("app-synchronizer", _.copy(priority = 0))`
	u.upErr = errors.New("compose up failed")
	if code := u.run(&upRecorder{}, &UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(pairLab)}); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("--apply-restart = %d", code)
	}
	u.upErr = nil
	u.mustRun(&UpOptions{Name: "lab"})
	if script := rendered(t, "lab", render.ConsoleScript); !strings.Contains(script, reset) {
		t.Errorf("nothing resets the priority:\n%s", script)
	}
	if s := readState(t, "lab"); s.Topology.Applied != savedPlanFor(t, "lab").Digest || s.Topology.ApplyPending {
		t.Error(appliedPlan(s))
	}
	u.mustUp("lab", pairLab)
}

func TestRunUp_AConnectionOfAnUnfinishedUpNeedsRecreateToGo(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", pairLab)
	connected := strings.NewReplacer("{app-synchronizer: {}}", "{app-synchronizer: {}, private: {}}").Replace(pairLab)
	connected = strings.TrimSuffix(connected, "[{name: app-synchronizer}]\n") + "[{name: app-synchronizer}, {name: private}]\n"
	u.failApplyRestart("lab", connected)

	for _, restart := range []bool{false, true} {
		rec := &upRecorder{}
		code := u.run(rec, &UpOptions{Name: "lab", ApplyRestart: restart, Config: labInput(pairLab)})
		if code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, "recreate  validators.app-user.synchronizers.private: disconnects app-user from private") || !strings.Contains(rec.cause, "only with --recreate") {
			t.Errorf("the old file with --apply-restart %v = %d at %s: %s", restart, code, rec.failed, rec.cause)
		}
	}
	u.mustRun(&UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(connected + strings.Replace(brokenUser, "broken", "fixed", 1))})
	if plan := savedPlanFor(t, "lab"); len(plan.Users) != 1 || plan.Users[0].ID != "fixed" {
		t.Errorf("users %+v; a user that could not be created may go", plan.Users)
	}
	if code, rec := u.up("lab", pairLab); code != exitcode.ExitUserError || strings.Contains(rec.cause, "did not finish") {
		t.Errorf("after the up that finished = %d: %s", code, rec.cause)
	}
}

func blockOverlayEnv(t *testing.T, name string) (unblock func()) {
	t.Helper()
	path := filepath.Join(registry.DataDirFor(name), OverlayEnvFile)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunUp_ComparesAnotherFileWithAFirstUpThatNeverFinished(t *testing.T) {
	const removesBeta = "recreate  validators.beta: removes validator beta, which an up that did not finish declared"
	firstUp := func(t *testing.T) *configUp { return newFailedConfigUp(t, "lab") }
	recreate := func(t *testing.T) *configUp {
		u := newConfigUp(t)
		u.mustUp("lab", grownLab)
		u.upErr = errors.New("compose up failed")
		if code := u.run(&upRecorder{}, &UpOptions{Name: "lab", Recreate: true, Config: labInput(labConfig)}); code != exitcode.ExitRuntimeFailure {
			t.Fatalf("--recreate = %d", code)
		}
		u.upErr = nil
		return u
	}
	for what, start := range map[string]func(*testing.T) *configUp{"a first up": firstUp, "--recreate": recreate} {
		t.Run(what, func(t *testing.T) {
			recordProjectCalls(t)
			u := start(t)
			for yaml, change := range map[string]string{
				shrunkLab: removesBeta,
				strings.Replace(labConfig, configTag, "0.10.4", 1): "recreate  spliceVersion: changes the Splice version, which an up that did not finish declared",
			} {
				for _, restart := range []bool{false, true} {
					rec := &upRecorder{}
					code := u.run(rec, &UpOptions{Name: "lab", ApplyRestart: restart, Config: labInput(yaml)})
					if code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, change) || !strings.Contains(rec.cause, "only with --recreate") {
						t.Errorf("another file with --apply-restart %v = %d at %s: %s", restart, code, rec.failed, rec.cause)
					}
				}
			}
			if r := planReportFor(shrunkLab, "lab"); r.Changes == nil || r.Changes.Class != localnetconfig.ChangeRecreate {
				t.Errorf("config plan says %+v, up refuses", r.Changes)
			}

			started, err := localnetconfig.UnfinishedPlans(readState(t, "lab"))
			if err != nil || len(started) != 1 {
				t.Fatalf("started plans %+v, %v", started, err)
			}
			added := strings.Replace(labConfig, "validators:\n", "validators:\n  - name: aaa\n", 1) + "    parties: [{hint: issuer}]\n"
			if r := planReportFor(added, "lab"); !r.Valid || r.Changes != nil {
				t.Errorf("config plan says %+v, up needs no flag", r.Changes)
			}
			u.mustUp("lab", added)
			plan := savedPlanFor(t, "lab")
			if was, is := nodeNamed(started[0], "alpha").Slot, nodeNamed(plan, "alpha").Slot; is != was || nodeNamed(plan, "aaa").Name == "" {
				t.Errorf("alpha moved from slot %d to %d; nodes %+v", was, is, plan.Nodes)
			}
			if left, err := localnetconfig.UnfinishedPlans(readState(t, "lab")); len(left) != 0 || err != nil {
				t.Errorf("after an up that finished: %+v, %v", left, err)
			}
		})
	}

	u := newFailedConfigUp(t, "again")
	recordProjectCalls(t)
	u.mustRun(&UpOptions{Name: "again", Recreate: true, Config: labInput(shrunkLab)})
	if nodeNamed(savedPlanFor(t, "again"), "beta").Name != "" {
		t.Error("beta is still there")
	}
}

func TestRunUp_AFirstUpThatStartedNothingIsNotCompared(t *testing.T) {
	u := newConfigUp(t)
	unblock := blockOverlayEnv(t, "lab")
	if code, _ := u.up("lab", labConfig); code != exitcode.ExitRuntimeFailure || u.stub.upCalls != 0 {
		t.Fatalf("first up = %d after %d compose ups", code, u.stub.upCalls)
	}
	unblock()
	u.mustUp("lab", shrunkLab)
}

func TestRunUp_AChangeThatDidNotReachTheServicesCanGo(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	unblock := blockOverlayEnv(t, "lab")
	if code := u.run(&upRecorder{}, &UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(grownLab)}); code != exitcode.ExitRuntimeFailure || u.stub.upCalls != 0 {
		t.Fatalf("--apply-restart = %d after %d compose ups", code, u.stub.upCalls)
	}
	unblock()
	u.mustUp("lab", labConfig)
	if nodeNamed(savedPlanFor(t, "lab"), "gamma").Name != "" {
		t.Error("gamma is still there")
	}
}

func TestRunUp_DoesNotStartAChangeItCannotRecord(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	if err := os.MkdirAll(filepath.Join(configDir("lab"), localnetconfig.PlanFile+".tmp", "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "lab", ApplyRestart: true, Config: labInput(grownLab)})
	if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepStartServices || rec.code != ErrCodeSaveConfig || u.stub.upCalls != 0 {
		t.Fatalf("RunUp = %d at %s (%s): %s, %d compose ups", code, rec.failed, rec.code, rec.summary, u.stub.upCalls)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusFailed {
		t.Error(appliedPlan(s))
	}
}
