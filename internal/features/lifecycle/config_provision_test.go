package lifecycle

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile/darfiletest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeNode struct {
	name     string
	parties  map[string]bool
	users    map[string]bool
	primary  map[string]string
	rights   map[string][]string
	wallets  []string
	userErr  error
	trying   func()
	seen     func()
	balances map[string]string
	uploads  int
	stored   map[string]bool
	vetted   map[string][]string
	syncs    []string
	forget   bool
	apart    int
	pending  int
	unseen   int
	reading  func()
}

func (n *fakeNode) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::" + n.name}, nil
}

func (n *fakeNode) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	if n.apart > 0 {
		n.apart--
		return nil, nil
	}
	out := []ledger.ConnectedSynchronizer{{Alias: "global", ID: "global::1"}}
	for _, alias := range n.syncs {
		if alias != "global" {
			out = append(out, ledger.ConnectedSynchronizer{Alias: alias, ID: alias + "::1"})
		}
	}
	return out, nil
}

func (n *fakeNode) ConnectedSynchronizersFor(_ context.Context, party string) ([]ledger.ConnectedSynchronizer, error) {
	if !n.parties[party] {
		return nil, nil
	}
	return n.ConnectedSynchronizersAll(context.Background())
}

func (n *fakeNode) GetParties(_ context.Context, ids []string) ([]*adminv2.PartyDetails, error) {
	if n.unseen > 0 {
		n.unseen--
		return nil, nil
	}
	var out []*adminv2.PartyDetails
	for _, id := range ids {
		if n.parties[id] {
			out = append(out, &adminv2.PartyDetails{Party: id, IsLocal: true})
		}
	}
	return out, nil
}

func (n *fakeNode) AllocateParty(_ context.Context, req *adminv2.AllocatePartyRequest) (*adminv2.AllocatePartyResponse, error) {
	id := req.GetPartyIdHint() + "::" + n.name
	n.parties[id] = true
	return &adminv2.AllocatePartyResponse{PartyDetails: &adminv2.PartyDetails{Party: id}}, nil
}

func (n *fakeNode) GetUser(_ context.Context, id string) (*adminv2.User, error) {
	if !n.users[id] {
		return nil, status.Error(codes.NotFound, "USER_NOT_FOUND")
	}
	return &adminv2.User{Id: id, PrimaryParty: n.primary[id]}, nil
}

func (n *fakeNode) grant(user string, rights []*adminv2.Right) {
	if n.rights == nil {
		n.rights = map[string][]string{}
	}
	for _, r := range rights {
		n.rights[user] = append(n.rights[user], provision.RightString(r))
	}
}

func (n *fakeNode) CreateUser(_ context.Context, u *adminv2.User, rights []*adminv2.Right) (*adminv2.User, error) {
	if n.trying != nil {
		n.trying()
	}
	if n.userErr != nil {
		return nil, n.userErr
	}
	if n.seen != nil {
		n.seen()
	}
	n.users[u.GetId()] = true
	if n.primary == nil {
		n.primary = map[string]string{}
	}
	n.primary[u.GetId()] = u.GetPrimaryParty()
	n.grant(u.GetId(), rights)
	return u, nil
}

func (n *fakeNode) GrantUserRights(_ context.Context, user string, rights []*adminv2.Right) ([]*adminv2.Right, error) {
	n.grant(user, rights)
	return rights, nil
}

func (n *fakeNode) GrantActAsAnyParty(_ context.Context, user string) error {
	n.grant(user, nil)
	n.rights[user] = append(n.rights[user], "CanActAsAnyParty")
	return nil
}

func (n *fakeNode) UserRights(_ context.Context, user string) ([]string, error) {
	if n.forget {
		return nil, nil
	}
	out := slices.Clone(n.rights[user])
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (n *fakeNode) Ready(context.Context) error { return nil }

func (n *fakeNode) WalletUsers(context.Context) ([]string, error) { return n.wallets, nil }

func (n *fakeNode) Onboard(_ context.Context, user, _ string) error {
	n.wallets = append(n.wallets, user)
	return nil
}

func (n *fakeNode) OpenRounds(context.Context) ([]provision.MiningRound, error) {
	return []provision.MiningRound{{Number: 1, AmuletPrice: "1", OpensAt: time.Now().Add(-time.Minute)}}, nil
}

type fakeWallet struct {
	node *fakeNode
	user string
}

func (w fakeWallet) Balance(context.Context) (string, error) {
	if w.node.reading != nil {
		w.node.reading()
	}
	if w.node.pending > 0 {
		w.node.pending--
		return "", provision.Pending("the wallet has not started yet")
	}
	return cmp.Or(w.node.balances[w.user], "0"), nil
}

func (w fakeWallet) Tap(_ context.Context, amount, _ string) error {
	if w.node.balances == nil {
		w.node.balances = map[string]string{}
	}
	w.node.balances[w.user] = amount
	return nil
}

func (n *fakeNode) GetPackageStatus(_ context.Context, id string) (*lapiv2.GetPackageStatusResponse, error) {
	if !n.stored[id] {
		return &lapiv2.GetPackageStatusResponse{}, nil
	}
	return &lapiv2.GetPackageStatusResponse{PackageStatus: lapiv2.PackageStatus_PACKAGE_STATUS_REGISTERED}, nil
}

func (n *fakeNode) UploadDarFile(_ context.Context, req *adminv2.UploadDarFileRequest) (*adminv2.UploadDarFileResponse, error) {
	info, err := darfile.OpenBytes(req.GetDarFile())
	if err != nil {
		return nil, err
	}
	if n.stored == nil {
		n.stored = map[string]bool{}
	}
	n.stored[info.MainPackageID] = true
	n.uploads++
	return &adminv2.UploadDarFileResponse{}, nil
}

func (n *fakeNode) ListVettedPackages(_ context.Context, filter ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	var out []*lapiv2.VettedPackages
	syncs := filter.SynchronizerIDs
	if len(syncs) == 0 {
		syncs = slices.Sorted(maps.Keys(n.vetted))
	}
	for _, sync := range syncs {
		row := &lapiv2.VettedPackages{ParticipantId: "participant::" + n.name, SynchronizerId: sync}
		for _, id := range n.vetted[sync] {
			row.Packages = append(row.Packages, &lapiv2.VettedPackage{PackageId: id})
		}
		out = append(out, row)
	}
	return out, nil
}

func (n *fakeNode) VetPackages(_ context.Context, synchronizerID string, packageIDs []string) error {
	if n.vetted == nil {
		n.vetted = map[string][]string{}
	}
	n.vetted[synchronizerID] = append(n.vetted[synchronizerID], packageIDs...)
	return nil
}

type fakeProvisionClients struct {
	nodes  map[string]*fakeNode
	states []*registry.State
	closed int
}

func (f *fakeProvisionClients) node(name string) *fakeNode {
	if f.nodes[name] == nil {
		f.nodes[name] = &fakeNode{name: name, parties: map[string]bool{}, users: map[string]bool{}}
	}
	return f.nodes[name]
}

func (f *fakeProvisionClients) Ledger(_ context.Context, node string) (provision.Ledger, error) {
	return f.node(node), nil
}

func (f *fakeProvisionClients) Validator(node string) (provision.Validator, error) {
	return f.node(node), nil
}

func (f *fakeProvisionClients) Wallet(node, user string) (provision.Wallet, error) {
	return fakeWallet{f.node(node), user}, nil
}

func (f *fakeProvisionClients) Close() error {
	f.closed++
	return nil
}

func fakeProvisioning(t *testing.T) *fakeProvisionClients {
	t.Helper()
	f := &fakeProvisionClients{nodes: map[string]*fakeNode{}}
	prevClients, prevRetry, prevSettle := newProvisionClients, provisionRetry, verifySettle
	t.Cleanup(func() { newProvisionClients, provisionRetry, verifySettle = prevClients, prevRetry, prevSettle })
	newProvisionClients = func(state *registry.State) provisionClients {
		f.states = append(f.states, state)
		for _, p := range participants.List(state) {
			f.node(p.Name).syncs = p.Synchronizers
		}
		return f
	}
	provisionRetry = provision.RetryPolicy{Initial: time.Millisecond, Max: time.Millisecond, Budget: 50 * time.Millisecond, Call: time.Second}
	verifySettle = provisionRetry
	return f
}

const provisionedLab = labConfig + `    parties: [{hint: issuer}]
    users: [{id: issuer-app, primaryParty: issuer, rights: [CanReadAs]}]
`

func readProvisionReport(t *testing.T, name string) provision.Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(configDir(name), localnetconfig.ProvisionFile))
	if err != nil {
		t.Fatal(err)
	}
	var r provision.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func appliedPlan(s *registry.State) string {
	return fmt.Sprintf("status %s, applied %q of %q, pending %v", s.Status, s.Topology.Applied, s.Topology.Digest, s.Topology.ApplyPending)
}

func TestRunUp_ProvisionsTheConfigAfterTheEndpoints(t *testing.T) {
	u := newConfigUp(t)
	var during *registry.State
	var stub provision.Report
	var planned bool
	u.prov.node("beta").seen = func() {
		during, _ = registry.Read("prov")
		stub = readProvisionReport(t, "prov")
		_, err := os.Stat(filepath.Join(configDir("prov"), localnetconfig.PlanFile))
		planned = err == nil
	}
	code, rec := u.up("prov", provisionedLab)
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if !slices.Equal(rec.started[len(rec.started)-3:], []progress.Step{progress.StepCaptureJWTs, progress.StepProvision, progress.StepVerify}) {
		t.Fatalf("steps %v: provision must follow capture_jwts and precede verify", rec.started)
	}
	if got := rec.finished[progress.StepVerify]; got != "9 declared checks met" {
		t.Errorf("verify detail %q", got)
	}
	if want := "Verified the LocalNet config: 9 declared checks met.\n"; !strings.Contains(rec.out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, rec.out.String())
	}
	if got := rec.finished[progress.StepProvision]; got != "3 created" {
		t.Fatalf("provision detail %q", got)
	}
	if want := "Provisioned the LocalNet config: 3 created. Report: " + filepath.Join(configDir("prov"), "provision.json"); !strings.Contains(rec.out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, rec.out.String())
	}
	beta := u.prov.node("beta")
	if !beta.parties["issuer::beta"] || !beta.users["issuer-app"] || !slices.Equal(beta.wallets, []string{"issuer-app"}) {
		t.Fatalf("beta after provisioning: %+v", beta)
	}
	if during == nil {
		t.Fatal("no record while provisioning")
	}
	if during.Status != registry.StatusCreating || during.Topology.Applied != "" || planned {
		t.Fatalf("while provisioning: %s, saved plan %v; want creating and no plan until it succeeds", appliedPlan(during), planned)
	}
	if during.Ports["participant_ledger_beta"] == 0 || during.Credentials["beta"].JWT == "" {
		t.Errorf("the record lacks the endpoints of beta while provisioning: ports %v", during.Ports)
	}
	if u.prov.closed != 2 || len(u.prov.states) != 2 || u.prov.states[0].Credentials["beta"].JWT == "" {
		t.Fatalf("clients: closed %d, states %d", u.prov.closed, len(u.prov.states))
	}
	state := readState(t, "prov")
	saved := savedPlanFor(t, "prov")
	if state.Status != registry.StatusRunning || state.Topology.Applied != saved.Digest || state.Topology.ApplyPending || len(saved.Users) != 1 {
		t.Fatalf("%s, baseline users %+v", appliedPlan(state), saved.Users)
	}
	if !slices.ContainsFunc(state.LastUpTimings, func(s registry.StepTiming) bool { return s.Step == string(progress.StepProvision) }) {
		t.Errorf("timings %+v lack the provision step", state.LastUpTimings)
	}
	report := readProvisionReport(t, "prov")
	if report.RunID == "" || report.FinishedAt == "" || report.Error != "" || len(report.Phases) != 6 {
		t.Fatalf("report %+v", report)
	}
	if stub.RunID != report.RunID || stub.FinishedAt != "" {
		t.Fatalf("the run was not recorded before provisioning: %+v", stub)
	}
}

func TestRunUp_AFailedProvisioningKeepsThePriorBaseline(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("prov", labConfig)
	before := savedPlanFor(t, "prov")
	u.prov.node("beta").userErr = status.Error(codes.InvalidArgument, "USER_ID_INVALID")
	code, rec := u.up("prov", provisionedLab)
	if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision || rec.code != ErrCodeProvision {
		t.Fatalf("RunUp = %d at %s (%s)", code, rec.failed, rec.code)
	}
	for _, want := range []string{"users: user issuer-app on beta: create", "USER_ID_INVALID", "the services are up", "run up again, with --file if you change the file"} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("cause %q lacks %q", rec.cause, want)
		}
	}
	if after := savedPlanFor(t, "prov"); after.Digest != before.Digest {
		t.Fatal("a failed provisioning advanced the baseline")
	}
	state := readState(t, "prov")
	if state.Status != registry.StatusFailed || state.Topology.Applied != before.Digest || !state.Topology.ApplyPending {
		t.Fatalf("%s; want failed so the next up recovers", appliedPlan(state))
	}
	report := readProvisionReport(t, "prov")
	if report.FinishedAt != "" || !strings.Contains(report.Error, "USER_ID_INVALID") {
		t.Fatalf("report %+v", report)
	}

	u.prov.node("beta").userErr = nil
	if code, rec := u.up("prov", provisionedLab); code != exitcode.ExitSuccess {
		t.Fatalf("retry: RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if retried := readProvisionReport(t, "prov"); retried.RunID != report.RunID || retried.FinishedAt == "" {
		t.Fatalf("retry ran as %q, want the unfinished run %q so its taps are not credited twice", retried.RunID, report.RunID)
	}
	if second, _ := u.up("prov", provisionedLab); second != exitcode.ExitSuccess || readProvisionReport(t, "prov").RunID == report.RunID {
		t.Fatal("a run after a finished one must get a new run id")
	}
}

func failProvisioningOf(t *testing.T, u *configUp, name string) {
	t.Helper()
	u.prov.node("beta").userErr = status.Error(codes.InvalidArgument, "USER_ID_INVALID")
	if code, rec := u.up(name, provisionedLab); code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision {
		t.Fatalf("up = %d at %s: %s", code, rec.failed, rec.cause)
	}
	u.prov.node("beta").userErr = nil
}

func TestRunUp_AFailedProvisioningIsNotRunningAndLeavesTheServicesUp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first string
	}{
		{"the first up", ""},
		{"a later up with a changed file", labConfig},
		{"a later up with the same file", provisionedLab},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newConfigUp(t)
			if tc.first != "" {
				u.mustUp("lab", tc.first)
				markStopped(t, "lab")
				u.prov.nodes = map[string]*fakeNode{}
			}
			stopped := 0
			prevStop := stopProjectContainers
			t.Cleanup(func() { stopProjectContainers = prevStop })
			stopProjectContainers = func(context.Context, string) error { stopped++; return nil }
			failProvisioningOf(t, u, "lab")
			if stopped != 0 || u.stub.upCalls != 1 {
				t.Errorf("stopped %d times after %d starts, want the services left up", stopped, u.stub.upCalls)
			}

			resetCantonPortsCache()
			prevList := reconcileContainersList
			t.Cleanup(func() { reconcileContainersList = prevList; resetCantonPortsCache() })
			reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) { return healthyCoreContainers(), nil }
			ReconcileOne(context.Background(), "lab")
			if s := readState(t, "lab"); s.Status != registry.StatusPartial {
				t.Errorf("reconciled to %s, want partial: the up did not finish", s.Status)
			}

			called := false
			var out, errw bytes.Buffer
			if code := RunRestart(context.Background(), &out, &errw, &RestartOptions{Name: "lab", NewRunner: okRestarter(&called, nil)}); code != exitcode.ExitUserError || called || !strings.Contains(errw.String(), "Run `localnet up lab`") {
				t.Errorf("restart = %d, restarted %v: %s", code, called, errw.String())
			}

			code, rec, said := u.start("lab", true)
			if code != exitcode.ExitSuccess || !strings.Contains(said, "the last up of \"lab\" with its LocalNet config did not finish") {
				t.Fatalf("start = %d at %s: %s %s", code, rec.failed, rec.cause, said)
			}
			if !slices.Contains(rec.started, progress.StepProvision) || !u.prov.node("beta").users["issuer-app"] {
				t.Errorf("start did not provision: steps %v", rec.started)
			}
			if s := readState(t, "lab"); s.Status != registry.StatusRunning || s.Topology.ApplyPending || s.Topology.Applied != savedPlanFor(t, "lab").Digest {
				t.Errorf("after start: %s", appliedPlan(s))
			}
		})
	}
}

func TestStartOverHTTP_FinishesAFailedProvisioning(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	failProvisioningOf(t, u, "lab")
	srv := stopStartMux(t)
	upOpts := stubStartPath(t, []containers.Info{{Service: "canton", State: "running"}})
	resp, err := http.Post(srv.URL+"/api/instances/lab/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("start = %d, want 202 for a full up", resp.StatusCode)
	}
	if opts := nextUp(t, upOpts); opts.Name != "lab" || opts.SkipProvision {
		t.Errorf("up opts = %+v", opts)
	}
	waitJobsDrain(t, 5*time.Second)
}

func TestRunUp_AnInterruptedProvisioningFailsTheInstance(t *testing.T) {
	u := newConfigUp(t)
	u.prov.node("beta").userErr = status.Error(codes.Unavailable, "shutting down")
	u.prov.node("beta").trying = func() { u.cancel() }
	code, rec := u.up("lab", provisionedLab)
	if code != exitcode.ExitTimeout || rec.failed != progress.StepProvision || rec.summary != "Interrupted while provisioning the LocalNet config" {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.summary)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusFailed || !localnetconfig.Unapplied(s) {
		t.Error(appliedPlan(s))
	}
}

func TestRunUp_FailsWhenThePlanCannotBeSavedAfterProvisioning(t *testing.T) {
	u := newConfigUp(t)
	u.prov.node("beta").seen = func() {
		if err := os.MkdirAll(filepath.Join(configDir("lab"), localnetconfig.PlanFile+".tmp", "blocker"), 0o755); err != nil {
			t.Error(err)
		}
	}
	code, rec := u.up("lab", provisionedLab)
	if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision || rec.code != ErrCodeSaveConfig || rec.summary != "Could not save the plan of the LocalNet config" {
		t.Fatalf("RunUp = %d at %s (%s): %s", code, rec.failed, rec.code, rec.summary)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusFailed || s.Topology.Applied != "" {
		t.Error(appliedPlan(s))
	}
}

func TestRunUp_SkipProvision(t *testing.T) {
	u := newConfigUp(t)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "skip", SkipProvision: true, Config: labInput(provisionedLab)}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	if slices.Contains(rec.started, progress.StepProvision) || len(u.prov.states) != 0 {
		t.Fatalf("provisioning ran: steps %v", rec.started)
	}
	if !rec.warnedOf("--skip-provision") {
		t.Fatalf("warnings %v", rec.warnings)
	}
	if s := readState(t, "skip"); s.Status != registry.StatusRunning || s.Topology.Applied != savedPlanFor(t, "skip").Digest || s.Topology.ApplyPending {
		t.Fatal(appliedPlan(s))
	}

	markStopped(t, "skip")
	again := &upRecorder{}
	if code := u.run(again, &UpOptions{Name: "skip"}); code != exitcode.ExitSuccess || !u.prov.node("beta").users["issuer-app"] {
		t.Fatalf("the next up = %d, users %v: --skip-provision holds for one up", code, u.prov.node("beta").users)
	}
}

func TestRunUp_NothingToProvision(t *testing.T) {
	u := newConfigUp(t)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "bare", SkipProvision: true, Config: labInput(labConfig)}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	if slices.Contains(rec.started, progress.StepProvision) || rec.warnedOf("--skip-provision") {
		t.Fatalf("a config without parties, users and packages: steps %v, warnings %v", rec.started, rec.warnings)
	}
}

func TestProvisions(t *testing.T) {
	run := &configRun{plan: &types.LocalNetConfigPlan{Parties: []types.LocalNetConfigPartyPlan{{Node: "beta", Hint: "issuer"}}}}
	if !run.provisions(&UpOptions{}) || run.provisions(&UpOptions{SkipProvision: true}) {
		t.Error("only an up without --skip-provision provisions")
	}
	var none *configRun
	if none.provisions(&UpOptions{}) {
		t.Error("an up without a LocalNet config provisions")
	}
}

const packagedLab = labConfig + "packages: [{name: assets, dar: deps/assets.dar, uploadTo: [beta]}, {project: app, uploadTo: [beta]}]\n"

func packagedLabDir(t *testing.T) (dir, file string) {
	t.Helper()
	dir = t.TempDir()
	darfiletest.Write(t, filepath.Join(dir, "deps", "assets.dar"))
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "daml.yaml"), []byte("name: app\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	darfiletest.WriteMain(t, filepath.Join(dir, "app", ".daml", "dist", "app-1.0.0.dar"), "app")
	file = filepath.Join(dir, "localnet.yaml")
	if err := os.WriteFile(file, []byte(packagedLab), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, file
}

func TestRunUp_FindsThePackagesNextToTheFile(t *testing.T) {
	u := newConfigUp(t)
	dir, file := packagedLabDir(t)
	want := []string{filepath.Join(dir, "deps", "assets.dar"), filepath.Join(dir, "app")}
	t.Chdir(t.TempDir())
	in, err := localnetconfig.ReadInput(file)
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string, code int, rec *upRecorder) {
		t.Helper()
		if code != exitcode.ExitSuccess {
			t.Fatalf("%s = %d at %s: %s", what, code, rec.failed, rec.cause)
		}
		beta := u.prov.node("beta")
		if beta.uploads != 2 || len(beta.stored) != 2 || len(beta.vetted["global::1"]) != 3 {
			t.Errorf("%s uploaded %d DARs and vetted %v", what, beta.uploads, beta.vetted)
		}
		if got := plannedProjects(t, "pkgs"); !slices.Equal(got, want) {
			t.Errorf("%s used %v, want %v", what, got, want)
		}
		u.prov.nodes = map[string]*fakeNode{}
		markStopped(t, "pkgs")
	}
	rec := &upRecorder{}
	check("up from another folder", u.run(rec, &UpOptions{Name: "pkgs", Config: in}), rec)

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	rec = &upRecorder{}
	check("up after the file has gone", u.run(rec, &UpOptions{Name: "pkgs"}), rec)
	code, rec, _ := u.start("pkgs", false)
	check("start after the file has gone", code, rec)
}

func moveAway(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
}

func readFileInput(t *testing.T, file string) *localnetconfig.Input {
	t.Helper()
	in, err := localnetconfig.ReadInput(file)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func provisionedIDs(t *testing.T, name string) map[string]string {
	t.Helper()
	dars, err := localnetconfig.ProvisionedDARs(readState(t, name))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for pkg, d := range dars {
		out[pkg] = d[0].MainPackageID
	}
	return out
}

func TestRunUp_KeepsTheProvisionedPackagesWhenTheirFolderIsGone(t *testing.T) {
	u := newConfigUp(t)
	dir, file := packagedLabDir(t)
	in := readFileInput(t, file)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "pkgs", Config: in}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	digest, projects := readState(t, "pkgs").Topology.Applied, plannedProjects(t, "pkgs")
	ids := provisionedIDs(t, "pkgs")
	moveAway(t, dir)

	check := func(what string, code int, rec *upRecorder) {
		t.Helper()
		if code != exitcode.ExitSuccess {
			t.Fatalf("%s = %d at %s: %s", what, code, rec.failed, rec.cause)
		}
		if beta := u.prov.node("beta"); beta.uploads != 0 {
			t.Errorf("%s uploaded %d DARs that are gone", what, beta.uploads)
		}
		for _, gone := range []string{"package assets stays as the last up left it", "package app stays as the last up left it"} {
			if !rec.warnedOf(gone) {
				t.Errorf("%s does not say %q: %v", what, gone, rec.warnings)
			}
		}
		if got := readState(t, "pkgs").Topology.Applied; got != digest || !slices.Equal(plannedProjects(t, "pkgs"), projects) {
			t.Errorf("%s changed the plan: %s with %v, was %s with %v", what, got, plannedProjects(t, "pkgs"), digest, projects)
		}
		if got := provisionedIDs(t, "pkgs"); !maps.Equal(got, ids) {
			t.Errorf("%s forgot the package IDs: %v, were %v", what, got, ids)
		}
		markStopped(t, "pkgs")
	}
	u.prov.node("beta").uploads = 0
	markStopped(t, "pkgs")
	for range 2 {
		rec = &upRecorder{}
		check("up without the file", u.run(rec, &UpOptions{Name: "pkgs"}), rec)
		code, rec, _ := u.start("pkgs", false)
		check("start", code, rec)
	}
	rec = &upRecorder{}
	check("up --skip-provision", u.run(rec, &UpOptions{Name: "pkgs", SkipProvision: true}), rec)
	rec = &upRecorder{}
	check("the up after it", u.run(rec, &UpOptions{Name: "pkgs"}), rec)

	rec = &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "pkgs", Config: in}); code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig || !strings.Contains(rec.cause, "deps/assets.dar not found") {
		t.Errorf("up with the file again = %d at %s: %s", code, rec.failed, rec.cause)
	}
}

func TestRunUp_UploadsThePackageThatIsStillThere(t *testing.T) {
	u := newConfigUp(t)
	dir, file := packagedLabDir(t)
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "pkgs", Config: readFileInput(t, file)}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	moveAway(t, filepath.Join(dir, "app"))
	u.prov.node("beta").uploads = 0
	delete(u.prov.node("beta").stored, provisionedIDs(t, "pkgs")["assets"])
	markStopped(t, "pkgs")
	rec = &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "pkgs"}); code != exitcode.ExitSuccess || u.prov.node("beta").uploads != 1 {
		t.Fatalf("RunUp = %d at %s: %s; uploaded %d DARs", code, rec.failed, rec.cause, u.prov.node("beta").uploads)
	}
	if !rec.warnedOf("package app stays") || rec.warnedOf("package assets stays") {
		t.Errorf("warnings %v", rec.warnings)
	}
}

func TestRunUp_NeedsTheFolderOfPackagesItNeverProvisioned(t *testing.T) {
	for name, first := range map[string]func(*testing.T, *configUp, *localnetconfig.Input){
		"skipped": func(t *testing.T, u *configUp, in *localnetconfig.Input) {
			rec := &upRecorder{}
			if code := u.run(rec, &UpOptions{Name: "pkgs", Config: in, SkipProvision: true}); code != exitcode.ExitSuccess {
				t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
			}
		},
		"added by a file that failed": func(t *testing.T, u *configUp, in *localnetconfig.Input) {
			u.mustUp("pkgs", labConfig)
			markStopped(t, "pkgs")
			u.upErr = errors.New("no such image")
			if code := u.run(&upRecorder{}, &UpOptions{Name: "pkgs", Config: in}); code == exitcode.ExitSuccess {
				t.Fatal("the up did not fail")
			}
			u.upErr = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := newConfigUp(t)
			dir, file := packagedLabDir(t)
			first(t, u, readFileInput(t, file))
			moveAway(t, dir)
			markStopped(t, "pkgs")
			rec := &upRecorder{}
			if code := u.run(rec, &UpOptions{Name: "pkgs"}); code != exitcode.ExitUserError || !strings.Contains(rec.cause, "deps/assets.dar not found") {
				t.Errorf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
			}
		})
	}
}

func TestCreate_FindsAMissingPackageBeforeTheServicesStart(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	for _, tc := range []struct{ name, pkg, says string }{
		{"a DAR", "{dar: " + gone + ", uploadTo: [beta]}", "packages[0].dar: " + gone + " not found"},
		{"a project", "{project: " + gone + ", uploadTo: [beta]}", "packages[0].project: project directory " + gone + " not found"},
	} {
		for _, base := range []string{"", t.TempDir()} {
			t.Run(fmt.Sprintf("%s, with a base dir %v", tc.name, base != ""), func(t *testing.T) {
				u := newConfigUp(t)
				opts := upOptionsFromRequest(types.CreateInstanceRequest{Name: "lab", ConfigYAML: labConfig + "packages: [" + tc.pkg + "]\n", ConfigBaseDir: base}, nil)
				if err := configConflicts(opts); err != nil {
					t.Fatalf("an absolute path needs no folder: %v", err)
				}
				rec := &upRecorder{}
				if code := u.run(rec, opts); code != exitcode.ExitUserError || rec.failed != progress.StepLoadConfig || !strings.Contains(rec.cause, tc.says) {
					t.Errorf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
				}
				if u.stub.upCalls != 0 {
					t.Error("the services were started")
				}
			})
		}
	}
}

func TestRunUp_AFileThatIsFixedHasToBePassedAgain(t *testing.T) {
	u := newConfigUp(t)
	broken := filepath.Join(t.TempDir(), "broken.dar")
	if err := os.WriteFile(broken, []byte("not a DAR"), 0o644); err != nil {
		t.Fatal(err)
	}
	fails := func(what string, code int, rec *upRecorder) {
		t.Helper()
		if code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepProvision || !strings.Contains(rec.cause, "dar broken") {
			t.Fatalf("%s = %d at %s: %s", what, code, rec.failed, rec.cause)
		}
	}
	code, rec := u.up("lab", labConfig+"packages: [{dar: "+broken+", uploadTo: [beta]}]\n")
	fails("up with the broken file", code, rec)
	rec = &upRecorder{}
	fails("up without a file", u.run(rec, &UpOptions{Name: "lab"}), rec)
	code, rec, _ = u.start("lab", true)
	fails("start", code, rec)
	u.mustUp("lab", labConfig)
}

func TestUpOptionsFromRequest_SkipProvision(t *testing.T) {
	opts := upOptionsFromRequest(types.CreateInstanceRequest{Name: "x", SkipProvision: true}, nil)
	if !opts.SkipProvision || opts.command() != "localnet up x --skip-provision" {
		t.Fatalf("skip_provision dropped: %+v, %q", opts, opts.command())
	}
}

func TestProvisionRunID_ReusesAnUnfinishedRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), localnetconfig.ProvisionFile)
	fresh := provisionRunID(path)
	if fresh == "" {
		t.Fatal("no run id")
	}
	if err := writeProvisionReport(path, &provision.Report{RunID: "abc"}); err != nil {
		t.Fatal(err)
	}
	if got := provisionRunID(path); got != "abc" {
		t.Fatalf("unfinished run: got %q, want abc", got)
	}
	if err := writeProvisionReport(path, &provision.Report{RunID: "abc", FinishedAt: "2026-12-05T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if got := provisionRunID(path); got == "abc" || got == "" {
		t.Fatalf("finished run: got %q, want a new id", got)
	}
}
