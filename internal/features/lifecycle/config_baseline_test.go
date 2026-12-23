package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func planReportFor(yaml, instance string) types.LocalNetConfigPlanResponse {
	return localnetconfig.PlanReport([]byte(yaml), localnetconfig.PlanOptions{Instance: instance, Baseline: localnetconfig.InstanceBaseline})
}

func TestPlanReport_ComparesWithTheBaselineUpSaved(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	saved := savedPlanFor(t, "lab")

	same := planReportFor(labConfig, "lab")
	if !same.Valid || same.Changes == nil || same.Changes.Basis != localnetconfig.BasisSaved || same.Changes.Class != localnetconfig.ChangeNone || len(same.Changes.Items) != 0 {
		t.Fatalf("plan of the file up applied: %+v", same.Changes)
	}
	if same.Plan.Digest != saved.Digest {
		t.Fatalf("plan digest %s, saved %s: the preview and up disagree", same.Plan.Digest, saved.Digest)
	}
	for _, n := range saved.Nodes {
		if got := nodeNamed(same.Plan, n.Name); got.Slot != n.Slot || got.Ports != n.Ports {
			t.Errorf("%s: planned slot %d ports %+v, saved slot %d ports %+v", n.Name, got.Slot, got.Ports, n.Slot, n.Ports)
		}
	}

	unpinned := strings.Replace(labConfig, "spliceVersion: 0.10.2\n", "", 1)
	if r := planReportFor(unpinned, "lab"); !r.Valid || r.Plan.SpliceVersion != "0.10.2" || r.Changes.Class != localnetconfig.ChangeNone {
		t.Fatalf("a file without spliceVersion must plan with the instance's version, as up does: %+v %+v", r.Issues, r.Changes)
	}

	grown := planReportFor(labConfig+"    parties: [{hint: bob}]\n", "lab")
	if grown.Changes.Basis != localnetconfig.BasisSaved || grown.Changes.Class != localnetconfig.ChangeProvision {
		t.Fatalf("grown: %+v", grown.Changes)
	}
}

func TestRunUp_RefusesWhenTheSavedPlanIsLost(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.PlanFile)); err != nil {
		t.Fatal(err)
	}
	for _, yaml := range []string{labConfig, labConfig + "  - name: gamma\n"} {
		code, rec := u.up("lab", yaml)
		if code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, "its saved plan is missing") || !strings.Contains(rec.cause, "localnet up lab --recreate") {
			t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
		}
	}
	if u.stub.upCalls != 0 {
		t.Error("compose ran without a baseline")
	}
	r := planReportFor(labConfig, "lab")
	if r.Changes != nil || len(r.Issues) == 0 || !strings.Contains(r.Issues[len(r.Issues)-1].Message, "its saved plan is missing") {
		t.Fatalf("plan with a lost baseline: %+v", r.Issues)
	}
	if plan, _, err := localnetconfig.PlanOf(readState(t, "lab")); plan != nil || !errors.Is(err, localnetconfig.ErrLostBaseline) {
		t.Fatalf("plan %+v, %v", plan, err)
	}
}

func TestRunUp_AnInterruptedFirstUpHasNoBaselineToKeep(t *testing.T) {
	u := newConfigUp(t)
	s := u.mustUp("lab", labConfig)
	s.Topology.Applied = ""
	s.Status = registry.StatusFailed
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.PlanFile)); err != nil {
		t.Fatal(err)
	}
	after := u.mustUp("lab", labConfig+"  - name: gamma\n")
	if after.Topology.Applied != savedPlanFor(t, "lab").Digest {
		t.Fatalf("applied %q, saved %q", after.Topology.Applied, savedPlanFor(t, "lab").Digest)
	}
}

func TestRunUp_FailsWhenThePlanCannotBeSaved(t *testing.T) {
	u := newConfigUp(t)
	u.onWait = func() {
		if err := os.MkdirAll(filepath.Join(configDir("lab"), localnetconfig.PlanFile+".tmp", "blocker"), 0o755); err != nil {
			t.Error(err)
		}
	}
	code, rec := u.up("lab", labConfig)
	if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepCaptureJWTs || rec.summary != "Could not save the plan of the LocalNet config" || rec.code != ErrCodeSaveConfig {
		t.Fatalf("RunUp = %d at %s (%s): %s", code, rec.failed, rec.code, rec.summary)
	}
	s := readState(t, "lab")
	if s.Status != registry.StatusFailed || s.Topology.Applied != "" {
		t.Fatalf("status %s applied %q", s.Status, s.Topology.Applied)
	}
	if plan, err := localnetconfig.SavedPlan(s); plan != nil || err != nil {
		t.Fatalf("saved plan %v, %v", plan, err)
	}
}

const remoteConfig = "remote: {host: vps.example.com, user: ops}\n" + labConfig

func TestRunUp_RefusesARemoteConfig(t *testing.T) {
	u := newConfigUp(t)
	code, rec := u.up("far", remoteConfig)
	if code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig || rec.code != ErrCodeRemoteConfig {
		t.Fatalf("RunUp = %d at %s (%s)", code, rec.failed, rec.code)
	}
	for _, want := range []string{"far runs on this machine, and the remote block names ops@vps.example.com", "--ignore-remote"} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("cause %q lacks %q", rec.cause, want)
		}
	}
	if u.stub.upCalls != 0 {
		t.Error("compose ran for a remote config")
	}
	if _, err := registry.Read("far"); !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("a refused remote config was registered: %v", err)
	}
}

func TestRunUp_IgnoreRemoteStartsTheFileHere(t *testing.T) {
	u := newConfigUp(t)
	const ignoring = "ignoring the remote block for vps.example.com"
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "host", IgnoreRemote: true, Config: labInput(remoteConfig)}); code != exitcode.ExitSuccess || !rec.warnedOf(ignoring) {
		t.Fatalf("--ignore-remote = %d at %s: %s; warnings %v", code, rec.failed, rec.cause, rec.warnings)
	}

	markStopped(t, "host")
	code, rec, out := u.start("host", false)
	if code != exitcode.ExitSuccess || rec.warnedOf(ignoring) {
		t.Fatalf("start replays the saved remote file = %d at %s: %s %s; warnings %v", code, rec.failed, rec.cause, out, rec.warnings)
	}
	warnsRemote := func(instance string) bool {
		return slices.ContainsFunc(planReportFor(remoteConfig, instance).Issues, func(i types.LocalNetConfigIssue) bool { return i.Code == localnetconfig.CodeRemote })
	}
	if warnsRemote("host") || !warnsRemote("elsewhere") {
		t.Fatalf("remote warning: on its host %v, for a new instance %v", warnsRemote("host"), warnsRemote("elsewhere"))
	}

	u.mustUp("lab", labConfig)
	if code, rec := u.up("lab", remoteConfig); code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig || rec.code != ErrCodeRemoteConfig {
		t.Fatalf("a remote file on an instance of this machine = %d at %s: %s", code, rec.failed, rec.cause)
	}
}
