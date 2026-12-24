package lifecycle

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile/darfiletest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type applyOptions = localnetconfig.ApplyOptions

const bobLab = labConfig + "    parties: [{hint: bob}]\n"

func applyConfig(t *testing.T, name string, opts applyOptions) (int, *upRecorder) {
	t.Helper()
	rec := &upRecorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return ApplyConfig(ctx, rec, name, opts), rec
}

func mustApply(t *testing.T, name string, opts applyOptions) *upRecorder {
	t.Helper()
	code, rec := applyConfig(t, name, opts)
	if code != exitcode.ExitSuccess {
		t.Fatalf("apply = %d at %s: %s: %s\n%s", code, rec.failed, rec.summary, rec.cause, rec.out.String())
	}
	return rec
}

func savedCopy(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(configDir(name), localnetconfig.InputFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestApplyConfig_ProvisionsTheChangesOfARunningInstance(t *testing.T) {
	u := newConfigUp(t)
	before := u.mustUp("prov", labConfig)
	composeRuns := u.stub.upCalls

	rec := mustApply(t, "prov", applyOptions{Input: labInput("name: other\n" + bobLab)})
	if !slices.Equal(rec.warnings, []string{"/lab/localnet.yaml names instance other; using it for prov"}) {
		t.Errorf("warnings %q", rec.warnings)
	}
	if !slices.Equal(rec.started, progress.ApplySteps()) || rec.finished[progress.StepProvision] != "1 created" {
		t.Errorf("steps %v, provision %q", rec.started, rec.finished[progress.StepProvision])
	}
	for _, want := range []string{"Applying 1 change to prov:\n  provision  validators.beta.parties.bob: adds party bob\n", "Provisioned the LocalNet config: 1 created. Report: "} {
		if !strings.Contains(rec.out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, rec.out.String())
		}
	}
	if !strings.HasSuffix(rec.finished[progress.StepPlan], "changes: provision") || rec.done != "Applied the LocalNet config to prov and verified it" {
		t.Errorf("plan detail %q, done %q", rec.finished[progress.StepPlan], rec.done)
	}
	if !u.prov.node("beta").parties["bob::beta"] || u.stub.upCalls != composeRuns {
		t.Errorf("parties on beta %v; compose ran %d times more", u.prov.node("beta").parties, u.stub.upCalls-composeRuns)
	}
	s, plan := readState(t, "prov"), savedPlanFor(t, "prov")
	if len(plan.Parties) != 1 || s.Topology.Digest != plan.Digest || s.Topology.Applied != plan.Digest || s.Topology.ApplyPending || s.Status != registry.StatusRunning {
		t.Errorf("parties %+v, %s", plan.Parties, appliedPlan(s))
	}
	if s.Topology.Fingerprint != before.Topology.Fingerprint || len(s.Topology.Participants) != len(before.Topology.Participants) {
		t.Errorf("topology %+v, was %+v", s.Topology, before.Topology)
	}
	if savedCopy(t, "prov") != "name: other\n"+bobLab {
		t.Errorf("saved copy %q", savedCopy(t, "prov"))
	}
	if last := lastVerify(t, "prov"); last.Overall != types.CheckHealthy {
		t.Errorf("last verify %+v", last)
	}
}

func TestApplyConfig_AppliesTheSavedFileAgain(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("prov", provisionedLab)
	source := readState(t, "prov").Topology.Source
	delete(u.prov.node("beta").parties, "issuer::beta")

	rec := mustApply(t, "prov", applyOptions{})
	if !strings.HasPrefix(rec.out.String(), "The saved LocalNet config changes nothing on prov; provisioning it again.\n") || !strings.HasSuffix(rec.finished[progress.StepPlan], "changes: none") {
		t.Errorf("output %q, plan detail %q", rec.out.String(), rec.finished[progress.StepPlan])
	}
	if !u.prov.node("beta").parties["issuer::beta"] {
		t.Error("the missing party was not created again")
	}
	if got := readState(t, "prov").Topology.Source; got != source || savedCopy(t, "prov") != provisionedLab {
		t.Errorf("source %q, saved copy %q", got, savedCopy(t, "prov"))
	}
}

func TestApplyConfig_RepairsWhatASnapshotNeeds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T)
		opts   applyOptions
		remedy string
	}{
		{"a lost copy of the file", func(t *testing.T) {
			if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.InputFile)); err != nil {
				t.Fatal(err)
			}
		}, applyOptions{Input: labInput(bobLab)}, "`localnet config apply lab --file <file>`"},
		{"a record that was not saved", func(t *testing.T) {
			s := readState(t, "lab")
			s.Topology.Applied = "sha256:before"
			writeState(t, s)
		}, applyOptions{}, "`localnet config apply lab`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newConfigUp(t)
			u.mustUp("lab", bobLab)
			record := func() error {
				state, err := registry.ReadWithDataDir("lab")
				if err != nil {
					t.Fatal(err)
				}
				return snapshotfile.RecordConfig(state, &types.Snapshot{})
			}
			tc.damage(t)
			if err := record(); err == nil || !strings.Contains(err.Error(), tc.remedy) {
				t.Errorf("err = %v, want %s", err, tc.remedy)
			}
			mustApply(t, "lab", tc.opts)
			if err := record(); err != nil || savedCopy(t, "lab") != bobLab {
				t.Errorf("after the apply: %v, file %q", err, savedCopy(t, "lab"))
			}
		})
	}
}

func TestApplyConfig_ABalanceBelowTheDeclaredAmuletsFailsTheVerify(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	rec := &upRecorder{}
	u.whileVerifying(rec, func() { u.prov.node("beta").balances["app"] = "40" })
	code := ApplyConfig(context.Background(), rec, "lab", applyOptions{Input: labInput(fundedLab)})
	if code != exitcode.ExitCheckFailed || rec.failed != progress.StepVerify || rec.done != "" || !strings.HasPrefix(rec.cause, "declared.balance.beta.bank; ") {
		t.Fatalf("apply = %d at %s: %s, done %q", code, rec.failed, rec.cause, rec.done)
	}
}

func TestApplyConfig_APhaseRunKeepsTheRecordedPackages(t *testing.T) {
	u := newConfigUp(t)
	_, file := packagedLabDir(t)
	u.mustRun(&UpOptions{Name: "lab", Config: readFileInput(t, file)})
	plan := rendered(t, "lab", localnetconfig.PlanFile)
	if len(provisionedIDs(t, "lab")) != 2 {
		t.Fatalf("recorded packages %v", provisionedIDs(t, "lab"))
	}
	for _, phase := range []provision.Phase{provision.PhaseUsers, provision.PhasePackages} {
		mustApply(t, "lab", applyOptions{Phase: string(phase)})
		if after := rendered(t, "lab", localnetconfig.PlanFile); after != plan {
			t.Errorf("the %s phase changed the saved plan:\n%s\nwas\n%s", phase, after, plan)
		}
	}
}

func TestApplyConfig_APhaseRunRecordsTheRebuiltPackages(t *testing.T) {
	for phase, want := range map[provision.Phase]int{
		provision.PhasePackages: exitcode.ExitCheckFailed,
		provision.PhaseVetting:  exitcode.ExitSuccess,
	} {
		t.Run(string(phase), func(t *testing.T) {
			u := newConfigUp(t)
			dir, file := packagedLabDir(t)
			u.mustRun(&UpOptions{Name: "lab", Config: readFileInput(t, file)})
			before, plan, projects := provisionedIDs(t, "lab"), savedPlanFor(t, "lab"), plannedProjects(t, "lab")

			darfiletest.WriteMain(t, filepath.Join(dir, "app", ".daml", "dist", "app-1.0.0.dar"), "rebuilt")
			if code, rec := applyConfig(t, "lab", applyOptions{Phase: string(phase)}); code != want {
				t.Fatalf("apply = %d at %s: %s", code, rec.failed, rec.cause)
			}
			after := provisionedIDs(t, "lab")
			if after["app"] == before["app"] || after["app"] == "" || after["assets"] != before["assets"] {
				t.Errorf("recorded packages %v, were %v", after, before)
			}
			if savedPlanFor(t, "lab").Digest != plan.Digest || !slices.Equal(plannedProjects(t, "lab"), projects) {
				t.Error("the phase run changed the saved plan")
			}
			if s := readState(t, "lab"); s.Topology.Applied != plan.Digest || s.Topology.Digest != plan.Digest {
				t.Error(appliedPlan(s))
			}
		})
	}
}

func TestApplyConfig_APhaseRunLeavesTheSavedPlanAsItWas(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", fundedLab)
	planFile := filepath.Join(configDir("lab"), localnetconfig.PlanFile)
	plan, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatal(err)
	}
	record := *readState(t, "lab").Topology
	delete(u.prov.node("beta").balances, "app")

	rec := mustApply(t, "lab", applyOptions{Phase: string(provision.PhaseFunding)})
	if !strings.HasPrefix(rec.out.String(), "Running the funding phase of the LocalNet config of lab again.\n") || rec.done != "Ran the funding phase on lab and verified the instance against its LocalNet config" {
		t.Errorf("output %q, done %q", rec.out.String(), rec.done)
	}
	if got := readProvisionReport(t, "lab").Phases; len(got) != 1 || got[0].Name != provision.PhaseFunding {
		t.Errorf("phases %+v", got)
	}
	requireResult(t, *lastVerify(t, "lab"), "declared.balance.beta.bank", types.CheckPass, "at least 100")
	if after, _ := os.ReadFile(planFile); string(after) != string(plan) {
		t.Error("a phase run changed the saved plan")
	}

	code, rec := applyConfig(t, "lab", applyOptions{Phase: "funding", Input: labInput(strings.Replace(fundedLab, `"100"`, `"200"`, 1))})
	if code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, "raises the Amulet balance") || !strings.Contains(rec.cause, "without --phase first") {
		t.Errorf("a phase of a changed file = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if after := readState(t, "lab").Topology; after.Digest != record.Digest || after.Applied != record.Applied || savedCopy(t, "lab") != fundedLab {
		t.Errorf("the record or the copy changed: %+v", after)
	}
}

func TestApplyConfig_RefusesWhatItCannotApply(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	seedPlainInstance(t, "plain")
	before := savedPlanFor(t, "lab").Digest
	for _, tc := range []struct {
		what, name string
		opts       applyOptions
		step       progress.Step
		says       []string
	}{
		{"restart", "lab", applyOptions{Input: labInput(grownLab)}, progress.StepPlan,
			[]string{"restart  validators.gamma", "`canton-devkit localnet up lab --file /lab/localnet.yaml --apply-restart`, which keeps the ledger data"}},
		{"recreate", "lab", applyOptions{Input: labInput(shrunkLab)}, progress.StepPlan,
			[]string{"recreate  validators.beta", "`canton-devkit localnet up lab --file /lab/localnet.yaml --recreate`, which deletes the ledger data"}},
		{"a request without a path", "lab", applyOptions{Input: &localnetconfig.Input{YAML: []byte(grownLab)}}, progress.StepPlan,
			[]string{"`canton-devkit localnet up lab --file <file> --apply-restart`"}},
		{"unknown phase", "lab", applyOptions{Phase: "minting"}, progress.StepAcquireLock,
			[]string{`"minting"`, "parties, users, wallets, funding, packages, vetting"}},
		{"remote", "lab", applyOptions{Input: labInput(remoteConfig)}, progress.StepLoadConfig,
			[]string{"the remote block names ops@vps.example.com", "remove the block"}},
		{"invalid", "lab", applyOptions{Input: labInput("version: 1\nvalidator: []\n")}, progress.StepLoadConfig,
			[]string{"/lab/localnet.yaml:2:1: error: validator"}},
		{"plain", "plain", applyOptions{}, progress.StepAcquireLock,
			[]string{"was not created from a LocalNet config", "`canton-devkit localnet up plain --file <file> --apply-restart`"}},
		{"missing", "nope", applyOptions{Input: labInput(labConfig)}, progress.StepAcquireLock,
			[]string{`No instance named "nope"`, "`canton-devkit localnet up nope --file /lab/localnet.yaml`"}},
	} {
		code, rec := applyConfig(t, tc.name, tc.opts)
		if code != exitcode.ExitUserError || rec.failed != tc.step {
			t.Errorf("%s: apply = %d at %s: %s: %s", tc.what, code, rec.failed, rec.summary, rec.cause)
			continue
		}
		for _, want := range tc.says {
			if !strings.Contains(rec.summary+": "+rec.cause, want) {
				t.Errorf("%s: %q: %q lacks %q", tc.what, rec.summary, rec.cause, want)
			}
		}
	}
	if savedPlanFor(t, "lab").Digest != before || savedCopy(t, "lab") != labConfig {
		t.Error("a refused apply changed what is saved")
	}
	release, err := registry.Lock("lab")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if code, rec := applyConfig(t, "lab", applyOptions{}); code != exitcode.ExitUserError || !strings.Contains(rec.summary, "another canton-devkit op holds the lock") {
		t.Errorf("apply during another operation = %d: %s", code, rec.summary)
	}
}

func TestApplyConfig_NamesTheNextCommandOfAnInstanceThatDoesNotRun(t *testing.T) {
	u := newConfigUp(t)
	fresh := u.mustUp("lab", labConfig)
	const localnet = "`canton-devkit localnet "
	for _, tc := range []struct {
		what   string
		change func(*registry.State)
		code   string
		says   []string
	}{
		{"paused", func(s *registry.State) { s.Status = registry.StatusPaused }, ErrCodeNotRunning, []string{"lab is paused", localnet + "resume lab`"}},
		{"stopped", func(s *registry.State) { s.Status = registry.StatusStopped }, ErrCodeNotRunning, []string{"lab is stopped", localnet + "start lab`"}},
		{"failed", func(s *registry.State) { s.Status = registry.StatusFailed }, ErrCodeNotRunning, []string{"lab is failed", localnet + "up lab`"}},
		{"stopped before its up finished", func(s *registry.State) { s.Status, s.Topology.ApplyPending = registry.StatusStopped, true }, ErrCodeNotRunning, []string{localnet + "up lab`"}},
		{"running before its up finished", func(s *registry.State) { s.Topology.ApplyPending = true }, ErrCodeNotRunning, []string{localnet + "down lab`", localnet + "up lab`"}},
		{"restored while it runs", func(s *registry.State) { s.RecreateContainers = true }, ErrCodeNotRunning, []string{"since a snapshot was loaded", localnet + "down lab`", localnet + "up lab`"}},
		{"half-loaded snapshot", func(s *registry.State) { s.Status, s.RestorePending = registry.StatusFailed, true }, ErrCodeRestorePending, []string{"not loaded completely from the snapshot", "`localnet restore lab --from <file>`"}},
	} {
		s, topology := *fresh, *fresh.Topology
		s.Topology = &topology
		tc.change(&s)
		writeState(t, &s)
		code, rec := applyConfig(t, "lab", applyOptions{Input: labInput(bobLab)})
		if code != exitcode.ExitUserError || rec.failed != progress.StepAcquireLock || rec.code != tc.code {
			t.Errorf("%s: apply = %d at %s (%s)", tc.what, code, rec.failed, rec.code)
		}
		for _, want := range tc.says {
			if !strings.Contains(rec.cause, want) {
				t.Errorf("%s: %q lacks %q", tc.what, rec.cause, want)
			}
		}
		if err := RefuseApply("lab", applyOptions{ApplyRestart: true}); (err != nil) != s.RestorePending {
			t.Errorf("%s: --apply-restart is refused with %v", tc.what, err)
		}
	}
	if _, ok := u.prov.nodes["beta"]; ok && u.prov.node("beta").parties["bob::beta"] {
		t.Error("a refused apply created bob")
	}
}

func TestRefuseApply_SaysBusyWhileAnUpRuns(t *testing.T) {
	u := newConfigUp(t)
	refusals := 0
	u.onWait = func() {
		refusals++
		if err := RefuseApply("lab", applyOptions{}); progress.CodeOf(err) != ErrCodeInstanceBusy || !strings.Contains(err.Error(), `instance "lab" is busy`) {
			t.Errorf("config apply during an up is refused with %v", err)
		}
	}
	u.mustUp("lab", labConfig)
	if err := RefuseApply("lab", applyOptions{}); err != nil || refusals != 1 {
		t.Errorf("after the up: %v, asked %d times during it", err, refusals)
	}
}

func TestApplyConfig_AFailureKeepsTheInstanceRunningOnItsOldPlan(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	before := savedPlanFor(t, "lab").Digest
	u.prov.node("beta").userErr = status.Error(codes.InvalidArgument, "USER_ID_INVALID")

	code, rec := applyConfig(t, "lab", applyOptions{Input: labInput(provisionedLab)})
	if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision || rec.code != ErrCodeProvision {
		t.Fatalf("apply = %d at %s (%s)", code, rec.failed, rec.code)
	}
	if !strings.Contains(rec.cause, "USER_ID_INVALID") || !strings.Contains(rec.cause, "the instance keeps running with what is in place, so fix this and apply the file again to create what is missing") {
		t.Errorf("cause %q", rec.cause)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusRunning || s.Topology.Applied != before || s.Topology.ApplyPending || savedCopy(t, "lab") != labConfig {
		t.Errorf("%s", appliedPlan(s))
	}
	failed := readProvisionReport(t, "lab").RunID

	u.prov.node("beta").userErr = nil
	mustApply(t, "lab", applyOptions{Input: labInput(provisionedLab)})
	if got := readProvisionReport(t, "lab").RunID; got != failed {
		t.Errorf("the retry ran as %q, want the unfinished run %q so its taps are not credited twice", got, failed)
	}

	delete(u.prov.node("beta").users, "issuer-app")
	u.prov.node("beta").userErr = status.Error(codes.InvalidArgument, "USER_ID_INVALID")
	if code, rec := applyConfig(t, "lab", applyOptions{}); code != exitcode.ExitRuntimeFailure || !strings.Contains(rec.cause, "so fix this and apply again to create what is missing") {
		t.Errorf("apply of the saved copy = %d: %s", code, rec.cause)
	}
}

func TestApplyConfig_AFailedVerifyKeepsWhatWasApplied(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	u.prov.node("beta").forget = true
	code, rec := applyConfig(t, "lab", applyOptions{Input: labInput(provisionedLab)})
	if code != exitcode.ExitCheckFailed || rec.failed != progress.StepVerify || rec.code != ErrCodeVerify || !strings.Contains(rec.cause, issuerApp) {
		t.Fatalf("apply = %d at %s (%s): %s", code, rec.failed, rec.code, rec.cause)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusRunning || s.Topology.Applied != savedPlanFor(t, "lab").Digest || savedCopy(t, "lab") != provisionedLab {
		t.Error(appliedPlan(s))
	}
}

func TestApplyConfig_FailsWhenThePlanCannotBeSaved(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	if err := os.MkdirAll(filepath.Join(configDir("lab"), localnetconfig.PlanFile+".tmp", "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, rec := applyConfig(t, "lab", applyOptions{Input: labInput(bobLab)})
	if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision || rec.code != ErrCodeSaveConfig || rec.summary != "Could not save the plan of the LocalNet config" || !strings.Contains(rec.cause, "but apply the file again so DevKit records them") {
		t.Fatalf("apply = %d at %s (%s): %s: %s", code, rec.failed, rec.code, rec.summary, rec.cause)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusRunning || s.Topology.Applied != savedPlanFor(t, "lab").Digest {
		t.Error(appliedPlan(s))
	}
}

func TestApplyConfig_AnInterruptExitsThree(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u.prov.node("beta").trying = cancel
	u.prov.node("beta").userErr = status.Error(codes.Unavailable, "stopping")
	rec := &upRecorder{}
	if code := ApplyConfig(ctx, rec, "lab", applyOptions{Input: labInput(provisionedLab)}); code != exitcode.ExitTimeout || rec.failed != progress.StepProvision {
		t.Fatalf("apply = %d at %s: %s: %s", code, rec.failed, rec.summary, rec.cause)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusRunning {
		t.Error(appliedPlan(s))
	}
}

func TestApplyConfig_KeepsAProvisionedPackageWhoseFolderIsGone(t *testing.T) {
	u := newConfigUp(t)
	dir, file := packagedLabDir(t)
	u.mustRun(&UpOptions{Name: "lab", Config: readFileInput(t, file)})
	want := provisionedIDs(t, "lab")

	added := filepath.Join(t.TempDir(), "extra.dar")
	darfiletest.WriteMain(t, added, "extra")
	grown := filepath.Join(dir, "grown.yaml")
	if err := os.WriteFile(grown, []byte(strings.Replace(packagedLab, "}]\n", "}, {dar: "+added+", uploadTo: [beta]}]\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	mustApply(t, "lab", applyOptions{Input: readFileInput(t, grown)})
	ids := provisionedIDs(t, "lab")
	if len(ids) != len(want)+1 {
		t.Fatalf("recorded packages %v, want one more than %v", ids, want)
	}

	moveAway(t, dir)
	mustApply(t, "lab", applyOptions{})
	if got := provisionedIDs(t, "lab"); len(got) != len(ids) {
		t.Errorf("recorded packages %v, want %v", got, ids)
	}
}

func TestApplyConfig_TheFlagsRunUp(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	for flag, opts := range map[string]applyOptions{"--apply-restart": {ApplyRestart: true}, "--recreate": {Recreate: true}} {
		opts.Input = labInput("version: 1\nspliceVersion: 0.10.2\nvalidator: []\n")
		code, rec := applyConfig(t, "lab", opts)
		if code != exitcode.ExitUserError || !slices.Equal(rec.started, []progress.Step{progress.StepLoadConfig}) {
			t.Errorf("%s = %d, steps %v; want the steps of up", flag, code, rec.started)
		}
	}
	if err := RefuseApply("nope", applyOptions{}); !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("unknown instance: %v", err)
	}
	seedPlainInstance(t, "plain")
	if err := RefuseApply("plain", applyOptions{Recreate: true}); !errors.Is(err, localnetconfig.ErrNotFromFile) {
		t.Errorf("--recreate of a plain instance without a file: %v", err)
	}
	if err := RefuseApply("plain", applyOptions{Recreate: true, Input: labInput(labConfig)}); err != nil {
		t.Errorf("--recreate of a plain instance from a file: %v", err)
	}
}

func TestApplyConfig_IgnoresTheRemoteBlockOfTheInstanceItRunsOn(t *testing.T) {
	u := newConfigUp(t)
	u.mustRun(&UpOptions{Name: "host", IgnoreRemote: true, Config: labInput(remoteConfig)})
	mustApply(t, "host", applyOptions{Input: labInput(remoteConfig + "    parties: [{hint: bob}]\n")})
	if !u.prov.node("beta").parties["bob::beta"] {
		t.Error("bob is missing on beta")
	}
}

func TestStartJob_RunsOneOfTwoAppliesAtOnce(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	jobsReset()
	hub := stream.New()
	t.Cleanup(hub.Close)
	creating, release := make(chan struct{}), make(chan struct{})
	u.prov.node("beta").seen = func() { close(creating); <-release }
	codes := make(chan int, 2)
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		StartJob(w, hub, "lab", types.OperationApply, "config apply", time.Minute, func(ctx context.Context, prog progress.Progress) int {
			code := ApplyConfig(ctx, prog, "lab", applyOptions{Input: labInput(provisionedLab)})
			codes <- code
			return code
		})
		return w
	}
	if w := post(); w.Code != http.StatusAccepted {
		t.Fatalf("first apply: %d %s", w.Code, w.Body)
	}
	<-creating
	if w := post(); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "INSTANCE_CREATING") {
		t.Errorf("second apply: %d %s", w.Code, w.Body)
	}
	close(release)
	if code := <-codes; code != exitcode.ExitSuccess {
		t.Errorf("the first apply = %d", code)
	}
	waitJobsDrain(t, 5*time.Second)
	if len(codes) != 0 {
		t.Error("the second apply ran")
	}
}
