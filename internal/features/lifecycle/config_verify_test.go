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
	"sync"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const issuerApp = "declared.user.beta.issuer-app"

func lastVerify(t *testing.T, name string) *types.CheckReport {
	t.Helper()
	r, err := localnetconfig.LastVerify(readState(t, name))
	if err != nil || r == nil {
		t.Fatalf("saved report %+v, %v", r, err)
	}
	return r
}

func TestRunUp_AFailedVerifyKeepsTheInstanceRunning(t *testing.T) {
	u := newConfigUp(t)
	u.prov.node("beta").forget = true
	code, rec := u.up("prov", provisionedLab)
	if code != exitcode.ExitCheckFailed || rec.failed != progress.StepVerify || rec.code != ErrCodeVerify {
		t.Fatalf("RunUp = %d at %s (%s), want exit 5 at verify", code, rec.failed, rec.code)
	}
	if rec.summary != "1 declared check is not met" {
		t.Errorf("summary %q", rec.summary)
	}
	for _, want := range []string{issuerApp, "canton-devkit localnet config verify prov"} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("cause %q lacks %q", rec.cause, want)
		}
	}
	for _, want := range []string{issuerApp, "2 declared rights are missing", "→ canton-devkit localnet config apply prov"} {
		if !strings.Contains(rec.out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, rec.out.String())
		}
	}
	state := readState(t, "prov")
	if state.Status != registry.StatusRunning || state.Topology.ApplyPending || state.Topology.Applied != savedPlanFor(t, "prov").Digest {
		t.Errorf("after a failed verify: %s", appliedPlan(state))
	}
	if last := lastVerify(t, "prov"); last.Overall != types.CheckUnhealthy {
		t.Errorf("saved report %+v", last)
	}

	u.prov.node("beta").forget = false
	report, err := VerifyConfig(context.Background(), "prov", check.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Results[0].ID != "registry.state" || report.Overall != types.CheckHealthy || len(report.Results) != 10 {
		t.Fatalf("report %+v", report)
	}
	for _, r := range report.Results[1:] {
		if !strings.HasPrefix(r.ID, "declared.") {
			t.Errorf("verify ran %s", r.ID)
		}
	}
	if last := lastVerify(t, "prov"); last.Overall != types.CheckHealthy {
		t.Errorf("saved report %+v", last)
	}
}

func TestRunUp_VerifiesTheWalletsOfThePrimaryPartiesThatUsersKeep(t *testing.T) {
	const parties = "    parties: [{hint: issuer}, {hint: bank, amulets: \"100\"}]\n"
	declared := func(user string) string { return labConfig + parties + "    users: [" + user + "]\n" }
	for _, tc := range []struct {
		what, first, second string
		holder              string
		wallet, message     string
		status              types.CheckStatus
	}{
		{"the funded party becomes a primary party", "{id: app, primaryParty: issuer}", "{id: app, primaryParty: bank}", "bank",
			"declared.wallet.beta.app", "app is onboarded for issuer::beta", types.CheckPass},
		{"the funded party is no longer a primary party", "{id: app, primaryParty: bank}", "{id: app, primaryParty: issuer}", "app",
			"declared.wallet.beta.bank", "app is onboarded for bank::beta", types.CheckPass},
		{"a user gets a primary party later", "{id: app, rights: [CanReadAsAnyParty]}", "{id: app, primaryParty: issuer, rights: [CanReadAsAnyParty]}", "bank",
			"declared.wallet.beta.app", "app has no primary party, so it gets no wallet", types.CheckSkip},
	} {
		t.Run(tc.what, func(t *testing.T) {
			u := newConfigUp(t)
			u.mustUp("lab", declared(tc.first))
			markStopped(t, "lab")
			u.mustUp("lab", declared(tc.second))
			if got := u.prov.node("beta").balances; len(got) != 1 || got[tc.holder] == "" {
				t.Fatalf("balances %v, want only one of %s", got, tc.holder)
			}
			last := *lastVerify(t, "lab")
			requireResult(t, last, tc.wallet, tc.status, tc.message)
			requireResult(t, last, "declared.balance.beta.bank", types.CheckPass, "holds 100, at least 100")
			requireResult(t, last, "declared.user.beta.app", types.CheckWarn, "provisioning keeps an existing user's primary party")
		})
	}
}

const fundedLab = labConfig + `    parties: [{hint: bank, amulets: "100"}]
    users: [{id: app, primaryParty: bank}]
`

func (u *configUp) whileVerifying(rec *upRecorder, do func()) {
	u.prov.node("beta").reading = func() {
		if slices.Contains(rec.started, progress.StepVerify) {
			do()
		}
	}
}

func TestRunUp_ABalanceBelowTheDeclaredAmuletsFailsTheVerify(t *testing.T) {
	u := newConfigUp(t)
	rec := &upRecorder{}
	u.whileVerifying(rec, func() { u.prov.node("beta").balances["app"] = "40" })
	code := u.run(rec, &UpOptions{Name: "lab", Config: labInput(fundedLab)})
	if code != exitcode.ExitCheckFailed || rec.failed != progress.StepVerify || !strings.HasPrefix(rec.cause, "declared.balance.beta.bank; ") {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	requireResult(t, *lastVerify(t, "lab"), "declared.balance.beta.bank", types.CheckFail, "holds 40, declared at least 100",
		applyLab)

	report, err := VerifyConfig(context.Background(), "lab", check.Request{})
	if err != nil {
		t.Fatal(err)
	}
	requireResult(t, report, "declared.balance.beta.bank", types.CheckWarn, "holds 40, declared at least 100")
}

func TestRunUp_AnInterruptedVerifyKeepsTheInstanceRunning(t *testing.T) {
	u := newConfigUp(t)
	rec := &upRecorder{}
	u.whileVerifying(rec, func() { u.cancel() })
	code := u.run(rec, &UpOptions{Name: "lab", Config: labInput(fundedLab)})
	if code != exitcode.ExitTimeout || rec.failed != progress.StepVerify || !strings.HasPrefix(rec.summary, "Interrupted while verifying") {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.summary)
	}
	state := readState(t, "lab")
	if state.Status != registry.StatusRunning || state.Topology.ApplyPending {
		t.Errorf("after an interrupted verify: %s", appliedPlan(state))
	}
	if last, err := localnetconfig.LastVerify(state); last != nil || err != nil {
		t.Errorf("an interrupted verify saved %+v, %v", last, err)
	}
}

func TestRunStart_VerifyWaitsForConnectionsAndWallets(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", fundedLab)
	beta := u.prov.node("beta")
	starting := func() { beta.apart, beta.pending = 2, 2 }

	markStopped(t, "lab")
	starting()
	code, rec, out := u.startAnd(true, "lab", true)
	if code != exitcode.ExitSuccess || beta.apart+beta.pending != 0 {
		t.Fatalf("start --verify = %d at %s: %s\n%s%s", code, rec.failed, rec.cause, out, rec.out.String())
	}

	starting()
	report, err := VerifyConfig(context.Background(), "lab", check.Request{})
	if err != nil {
		t.Fatal(err)
	}
	requireResult(t, report, "declared.connection.beta.global", types.CheckFail, "not connected to global",
		"canton-devkit localnet down lab", "canton-devkit localnet up lab")
	requireResult(t, report, "declared.balance.beta.bank", types.CheckFail, "the wallet has not started yet", applyLab)
}

func TestRunUp_SkipVerify(t *testing.T) {
	u := newConfigUp(t)
	u.prov.node("beta").forget = true
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "skip", SkipVerify: true, Config: labInput(provisionedLab)})
	if code != exitcode.ExitSuccess || slices.Contains(rec.started, progress.StepVerify) {
		t.Fatalf("RunUp = %d, steps %v", code, rec.started)
	}
	opts := upOptionsFromRequest(types.CreateInstanceRequest{Name: "x", SkipVerify: true}, nil)
	if !opts.SkipVerify || opts.command() != "localnet up x --skip-verify" {
		t.Fatalf("skip_verify dropped: %+v, %q", opts, opts.command())
	}
}

func TestVerifies_OnlyWhatAFileDeclares(t *testing.T) {
	bare := &configRun{plan: &types.LocalNetConfigPlan{}}
	declares := &configRun{plan: &types.LocalNetConfigPlan{Parties: []types.LocalNetConfigPartyPlan{{Node: "beta", Hint: "issuer"}}}}
	var none *configRun
	for _, tc := range []struct {
		what string
		run  *configRun
		opts UpOptions
		want bool
	}{
		{"a file", declares, UpOptions{}, true},
		{"no file", none, UpOptions{}, false},
		{"--skip-verify", declares, UpOptions{SkipVerify: true}, false},
		{"--skip-provision with parties", declares, UpOptions{SkipProvision: true}, false},
		{"--skip-provision with nodes only", bare, UpOptions{SkipProvision: true}, true},
	} {
		if got := tc.run.verifies(&tc.opts); got != tc.want {
			t.Errorf("%s: verifies = %v, want %v", tc.what, got, tc.want)
		}
	}
}

func TestVerifyConfig_AStoppedInstanceFailsAndSkipsTheRest(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("prov", provisionedLab)
	markStopped(t, "prov")
	report, err := VerifyConfig(context.Background(), "prov", check.Request{})
	if err != nil {
		t.Fatal(err)
	}
	requireResult(t, report, "registry.state", types.CheckFail, "the instance is stopped", "canton-devkit localnet start prov")
	if r := resultOf(t, report, issuerApp); r.Status != types.CheckSkip || r.Message != "skipped because registry.state did not pass" {
		t.Errorf("%s = %+v", r.ID, r)
	}
}

func TestVerifyConfig_WaitsUntilTheLedgerShowsAParty(t *testing.T) {
	const party = "declared.party.beta.issuer"
	u := checkConfigInstance(t, provisionedLab, readyCanton, readySplice, doneConsole)
	verifySettle.Budget = time.Minute

	u.prov.node("beta").unseen = 3
	report, err := VerifyConfig(context.Background(), "lab", check.Request{})
	if err != nil {
		t.Fatal(err)
	}
	requireResult(t, report, party, types.CheckPass, "issuer::beta on global")

	u.prov.node("beta").unseen = 1
	requireResult(t, collectCheck(t, "lab"), party, types.CheckFail, "issuer is not hosted on beta", applyLab)
}

func TestVerifyConfig_NeedsAnInstanceFromAFileThatWasApplied(t *testing.T) {
	u := newConfigUp(t)
	if _, err := VerifyConfig(context.Background(), "ghost", check.Request{}); !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("a missing instance: %v", err)
	}
	if err := registry.Write(&registry.State{Name: "plain", Status: registry.StatusRunning, DataDir: registry.DataDirFor("plain")}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyConfig(context.Background(), "plain", check.Request{}); !errors.Is(err, localnetconfig.ErrNotFromFile) {
		t.Errorf("a plain instance: %v", err)
	}
	u.prov.node("beta").userErr = errors.New("USER_ID_INVALID")
	if code, _ := u.up("fresh", provisionedLab); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("up = %d", code)
	}
	if _, err := VerifyConfig(context.Background(), "fresh", check.Request{}); !errors.Is(err, localnetconfig.ErrNotApplied) {
		t.Errorf("before an up finished: %v", err)
	}
}

func TestVerifyConfig_ChecksAPackageWhoseFolderIsGone(t *testing.T) {
	u := newConfigUp(t)
	dir, file := packagedLabDir(t)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "pkgs", Config: readFileInput(t, file)}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	moveAway(t, dir)
	verified := func() types.CheckReport {
		t.Helper()
		report, err := VerifyConfig(context.Background(), "pkgs", check.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if r := verified(); r.Overall != types.CheckHealthy {
		t.Fatalf("report %+v", r)
	}

	beta, ids := u.prov.node("beta"), provisionedIDs(t, "pkgs")
	beta.vetted["global::1"] = slices.DeleteFunc(beta.vetted["global::1"], func(id string) bool { return id == ids["app"] })
	r := verified()
	putBack := []string{"Put " + filepath.Join(dir, "app") + " back, so that it can be uploaded again.", "canton-devkit localnet config apply pkgs"}
	requireResult(t, r, "declared.vetting.app.beta.global", types.CheckFail, "1 of 2 packages are not vetted on global", putBack...)
	requireResult(t, r, "declared.package.app.beta", types.CheckPass, "1 DAR uploaded")
	delete(beta.stored, ids["app"])
	requireResult(t, verified(), "declared.package.app.beta", types.CheckFail, "not uploaded: app-1.0.0", putBack...)
}

func TestVerifyConfig_ApplyingDoesNotRevokeAnUndeclaredVetting(t *testing.T) {
	u := newConfigUp(t)
	dir, file := packagedLabDir(t)
	config := "dedicatedSynchronizers: {settlement: {}}\n" + labConfig + `    synchronizers: [{name: settlement}]
packages: [{name: assets, dar: deps/assets.dar, uploadTo: [app-provider, alpha, beta], vet: {global: [app-provider], settlement: [beta]}}]
`
	if err := os.WriteFile(file, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "pkgs", Config: readFileInput(t, file)}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	dar, err := provision.OpenDAR(filepath.Join(dir, "deps", "assets.dar"))
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"alpha", "beta"} {
		n := u.prov.node(node)
		n.vetted = map[string][]string{"global::1": dar.Packages, "settlement::1": n.vetted["settlement::1"]}
	}
	report, err := VerifyConfig(context.Background(), "pkgs", check.Request{StrictVetting: true})
	if err != nil {
		t.Fatal(err)
	}
	const message = "vetted on global, which the LocalNet config does not declare"
	requireResult(t, report, "declared.vetting.assets.alpha.global", types.CheckFail, message,
		"canton-devkit localnet dar remove "+dar.Main+" --instance pkgs --participant alpha")
	requireResult(t, report, "declared.vetting.assets.beta.global", types.CheckFail, message,
		"Declare the vetting of assets in the file, or revoke it on global with the Admin API of beta.")
}

func TestCollectCheck_IncludesWhatTheConfigDeclares(t *testing.T) {
	u := checkConfigInstance(t, provisionedLab, readyCanton, readySplice, doneConsole)
	requireResult(t, collectCheck(t, "lab"), issuerApp, types.CheckPass, "2 rights")

	u.prov.node("beta").forget = true
	requireResult(t, collectCheck(t, "lab"), issuerApp, types.CheckFail, "declared rights are missing", applyLab)

	closed := u.prov.closed
	collectCheck(t, "lab", "registry")
	if u.prov.closed != closed+1 {
		t.Error("the clients of the declared checks were not closed")
	}

	plan := filepath.Join(configDir("lab"), localnetconfig.PlanFile)
	if err := os.Remove(plan); err != nil {
		t.Fatal(err)
	}
	for _, r := range collectCheck(t, "lab").Results {
		if strings.HasPrefix(r.ID, "declared.") {
			t.Errorf("without a plan the report has %s", r.ID)
		}
	}
	if _, err := VerifyConfig(context.Background(), "lab", check.Request{}); !errors.Is(err, localnetconfig.ErrLostBaseline) {
		t.Errorf("verify without a plan: %v", err)
	}
}

func TestRunStart_VerifiesOnlyWhenAsked(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("prov", provisionedLab)
	u.prov.node("beta").forget = true

	for _, live := range []bool{true, false} {
		markStopped(t, "prov")
		if code, rec, out := u.start("prov", live); code != exitcode.ExitSuccess || slices.Contains(rec.started, progress.StepVerify) {
			t.Fatalf("plain start with containers %v = %d, steps %v: %s", live, code, rec.started, out)
		}
		markStopped(t, "prov")
		code, rec, out := u.startAnd(true, "prov", live)
		if code != exitcode.ExitCheckFailed || rec.failed != progress.StepVerify || !strings.Contains(rec.cause, issuerApp) {
			t.Fatalf("start --verify with containers %v = %d, cause %q: %s", live, code, rec.cause, out)
		}
		if s := readState(t, "prov"); s.Status != registry.StatusRunning {
			t.Errorf("status %s, want running", s.Status)
		}
	}

	u.prov.node("beta").forget = false
	if code, rec, out := u.startAnd(true, "prov", true); code != exitcode.ExitSuccess || !strings.Contains(out, "already running") || rec.finished[progress.StepVerify] != "9 declared checks met" || !strings.Contains(rec.out.String(), "Verified the LocalNet config: 9 declared checks met.\n") {
		t.Fatalf("start --verify on a running instance = %d, %v: %s%s", code, rec.finished, out, rec.out.String())
	}
}

func TestRunStart_VerifyNeedsAConfigAndTheWait(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	seedRunningInstance(t, "demo")
	markStopped(t, "demo")
	noUp := func(context.Context, progress.Progress, *UpOptions) int { t.Fatal("must not run up"); return 0 }
	for _, tc := range []struct {
		opts StartOptions
		want string
	}{
		{StartOptions{Name: "demo", Verify: true}, "was not created from a LocalNet config, so there is nothing to verify; drop --verify"},
		{StartOptions{Name: "fresh", Verify: true}, "create it with `localnet up fresh --file <file>`"},
		{StartOptions{Name: "demo", Verify: true, SkipWait: true}, "drop --no-wait"},
	} {
		opts := tc.opts
		opts.runUp = noUp
		var out, errw bytes.Buffer
		if code := RunStart(context.Background(), progress.NewTextProgress(&out, &errw), &out, &errw, &opts); code != exitcode.ExitUserError || !strings.Contains(errw.String(), tc.want) {
			t.Errorf("%+v: exit %d, %q", tc.opts, code, errw.String())
		}
	}
}

func TestStartCommand_VerifyFlag(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	seedRunningInstance(t, "demo")
	cmd := StartCommand()
	var errw bytes.Buffer
	cmd.SetOut(&errw)
	cmd.SetErr(&errw)
	cmd.SetArgs([]string{"demo", "--verify"})
	var code exitcode.ExitCodeError
	if err := cmd.Execute(); !errors.As(err, &code) || int(code) != exitcode.ExitUserError || !strings.Contains(errw.String(), "drop --verify") {
		t.Errorf("start --verify = %v: %s", err, errw.String())
	}
}

func TestStartOverHTTP_DoesNotVerify(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	markStopped(t, "lab")
	srv := stopStartMux(t)
	upOpts := stubStartPath(t, nil)
	resp, err := http.Post(srv.URL+"/api/instances/lab/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if opts := nextUp(t, upOpts); opts.Name != "lab" || !opts.SkipVerify {
		t.Errorf("up opts = %+v", opts)
	}
	waitJobsDrain(t, 5*time.Second)
}

func TestSaveVerifyReport_RunsAtTheSameTimeDoNotMix(t *testing.T) {
	u := newConfigUp(t)
	s := u.mustUp("lab", labConfig)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			report := types.CheckReport{SchemaVersion: types.SchemaVersion, Results: make([]types.CheckResult, 100*(i+1))}
			if err := saveVerifyReport(s, report); err != nil {
				t.Error(err)
			}
			if _, err := localnetconfig.LastVerify(s); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	files, err := filepath.Glob(filepath.Join(configDir("lab"), "*.tmp"))
	if err != nil || len(files) > 0 {
		t.Errorf("left behind: %v, %v", files, err)
	}
}

func TestVerifyConfig_AnUnusableCopyIsNotAppliedAgain(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", provisionedLab)
	u.prov.node("beta").forget = true
	verified := func() types.CheckReport {
		t.Helper()
		report, err := VerifyConfig(context.Background(), "lab", check.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	requireResult(t, verified(), issuerApp, types.CheckFail, "declared rights are missing", applyLab)
	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.InputFile)); err != nil {
		t.Fatal(err)
	}
	requireResult(t, verified(), issuerApp, types.CheckFail, "declared rights are missing", applyLab+" --file <file>")
}
