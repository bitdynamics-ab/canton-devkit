package localnet

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeNode struct {
	name    string
	parties map[string]bool
	users   map[string]bool
	wallets []string
	userErr error
	seen    func()
	balance string
}

func (n *fakeNode) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::" + n.name}, nil
}

func (n *fakeNode) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return []ledger.ConnectedSynchronizer{{Alias: "global", ID: "global::1"}}, nil
}

func (n *fakeNode) ConnectedSynchronizersFor(context.Context, string) ([]ledger.ConnectedSynchronizer, error) {
	return nil, nil
}

func (n *fakeNode) GetParties(_ context.Context, ids []string) ([]*adminv2.PartyDetails, error) {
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
	return &adminv2.User{Id: id}, nil
}

func (n *fakeNode) CreateUser(_ context.Context, u *adminv2.User, _ []*adminv2.Right) (*adminv2.User, error) {
	if n.userErr != nil {
		return nil, n.userErr
	}
	if n.seen != nil {
		n.seen()
	}
	n.users[u.GetId()] = true
	return u, nil
}

func (n *fakeNode) GrantUserRights(context.Context, string, []*adminv2.Right) ([]*adminv2.Right, error) {
	return nil, nil
}

func (n *fakeNode) GrantActAsAnyParty(context.Context, string) error { return nil }

func (n *fakeNode) Ready(context.Context) error { return nil }

func (n *fakeNode) WalletUsers(context.Context) ([]string, error) { return n.wallets, nil }

func (n *fakeNode) Onboard(_ context.Context, user, _ string) error {
	n.wallets = append(n.wallets, user)
	return nil
}

func (n *fakeNode) OpenRounds(context.Context) ([]provision.MiningRound, error) {
	return []provision.MiningRound{{Number: 1, AmuletPrice: "1", OpensAt: time.Now().Add(-time.Minute)}}, nil
}

func (n *fakeNode) Balance(context.Context) (string, error) { return n.balance, nil }

func (n *fakeNode) Tap(_ context.Context, amount, _ string) error {
	n.balance = amount
	return nil
}

func (n *fakeNode) GetPackageStatus(context.Context, string) (*lapiv2.GetPackageStatusResponse, error) {
	return &lapiv2.GetPackageStatusResponse{}, nil
}

func (n *fakeNode) UploadDarFile(context.Context, *adminv2.UploadDarFileRequest) (*adminv2.UploadDarFileResponse, error) {
	return &adminv2.UploadDarFileResponse{}, nil
}

func (n *fakeNode) ListVettedPackages(context.Context, ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	return nil, nil
}

func (n *fakeNode) UpdateVettedPackages(context.Context, ledger.VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error) {
	return &adminv2.UpdateVettedPackagesResponse{}, nil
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

func (f *fakeProvisionClients) Wallet(node, _ string) (provision.Wallet, error) {
	return f.node(node), nil
}

func (f *fakeProvisionClients) Close() error {
	f.closed++
	return nil
}

func fakeProvisioning(t *testing.T) *fakeProvisionClients {
	t.Helper()
	f := &fakeProvisionClients{nodes: map[string]*fakeNode{}}
	prevClients, prevRetry := newProvisionClients, provisionRetry
	t.Cleanup(func() { newProvisionClients, provisionRetry = prevClients, prevRetry })
	newProvisionClients = func(state *registry.State) provisionClients {
		f.states = append(f.states, state)
		return f
	}
	provisionRetry = provision.RetryPolicy{Initial: time.Millisecond, Max: time.Millisecond, Budget: 50 * time.Millisecond, Call: time.Second}
	return f
}

const provisionedLab = labTopology + `    parties: [{hint: issuer}]
    users: [{id: issuer-app, primaryParty: issuer, rights: [CanReadAs]}]
`

func readProvisionReport(t *testing.T, name string) provision.Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(topologyDir(name), TopologyProvisionFile))
	if err != nil {
		t.Fatal(err)
	}
	var r provision.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRunUp_ProvisionsTheTopologyAfterTheEndpoints(t *testing.T) {
	u := newTopologyUp(t)
	f := u.prov
	var during registry.Status
	var stub provision.Report
	f.node("beta").seen = func() {
		if s, err := registry.Read("prov"); err == nil {
			during = s.Status
		}
		stub = readProvisionReport(t, "prov")
	}
	code, rec := u.up("prov", provisionedLab)
	if code != ExitSuccess {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if i := slices.Index(rec.started, StepProvision); i != len(rec.started)-1 || rec.started[i-1] != StepCaptureJWTs {
		t.Fatalf("steps %v: provision must follow capture_jwts", rec.started)
	}
	if got := rec.finished[StepProvision]; got != "3 created" {
		t.Fatalf("provision detail %q", got)
	}
	beta := f.nodes["beta"]
	if !beta.parties["issuer::beta"] || !beta.users["issuer-app"] || !slices.Equal(beta.wallets, []string{"issuer-app"}) {
		t.Fatalf("beta after provisioning: %+v", beta)
	}
	if during != registry.StatusCreating {
		t.Fatalf("status while provisioning = %q, want creating until provisioning succeeds", during)
	}
	if f.closed != 1 || len(f.states) != 1 || f.states[0].Credentials["beta"].JWT == "" {
		t.Fatalf("clients: closed %d, states %d", f.closed, len(f.states))
	}
	state, _ := registry.Read("prov")
	if state.Status != registry.StatusRunning {
		t.Fatalf("status %s", state.Status)
	}
	if got := savedPlanFor(t, "prov").Users; len(got) != 1 {
		t.Fatalf("baseline users %+v", got)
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
	u := newTopologyUp(t)
	f := u.prov
	u.mustUp("prov", labTopology)
	before := savedPlanFor(t, "prov")
	f.node("beta").userErr = status.Error(codes.InvalidArgument, "USER_ID_INVALID")
	code, rec := u.up("prov", provisionedLab)
	if code != ExitRuntimeFailure || rec.failed != StepProvision {
		t.Fatalf("RunUp = %d at %s", code, rec.failed)
	}
	for _, want := range []string{"users: user issuer-app on beta: create", "USER_ID_INVALID"} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("cause %q lacks %q", rec.cause, want)
		}
	}
	if after := savedPlanFor(t, "prov"); after.Digest != before.Digest {
		t.Fatal("a failed provisioning advanced the baseline")
	}
	state, _ := registry.Read("prov")
	if state.Status != registry.StatusFailed {
		t.Fatalf("status %s, want failed so the next up recovers", state.Status)
	}
	report := readProvisionReport(t, "prov")
	if report.FinishedAt != "" || !strings.Contains(report.Error, "USER_ID_INVALID") {
		t.Fatalf("report %+v", report)
	}

	f.node("beta").userErr = nil
	if code, rec := u.up("prov", provisionedLab); code != ExitSuccess {
		t.Fatalf("retry: RunUp = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if retried := readProvisionReport(t, "prov"); retried.RunID != report.RunID || retried.FinishedAt == "" {
		t.Fatalf("retry ran as %q, want the unfinished run %q so its taps are not credited twice", retried.RunID, report.RunID)
	}
	if second, _ := u.up("prov", provisionedLab); second != ExitSuccess || readProvisionReport(t, "prov").RunID == report.RunID {
		t.Fatal("a run after a finished one must get a new run id")
	}
}

func TestRunUp_SkipProvision(t *testing.T) {
	u := newTopologyUp(t)
	f := u.prov
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "skip", SkipProvision: true, Topology: &TopologyInput{YAML: []byte(provisionedLab), Source: "/lab/localnet.yaml"}})
	if code != ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.cause)
	}
	if slices.Contains(rec.started, StepProvision) || len(f.states) != 0 {
		t.Fatalf("provisioning ran: steps %v", rec.started)
	}
	if len(rec.warnings) == 0 || !strings.Contains(strings.Join(rec.warnings, "\n"), "--skip-provision") {
		t.Fatalf("warnings %v", rec.warnings)
	}
	if savedPlanFor(t, "skip").Digest == "" {
		t.Fatal("no baseline")
	}
}

func TestRunUp_NothingToProvision(t *testing.T) {
	u := newTopologyUp(t)
	f := u.prov
	u.mustUp("bare", labTopology)
	if len(f.states) != 0 {
		t.Fatal("provisioning ran for a topology that declares no parties or users")
	}
}

func TestUpOptionsFromRequest_SkipProvision(t *testing.T) {
	if !UpOptionsFromRequest(types.CreateInstanceRequest{Name: "x", SkipProvision: true}).SkipProvision {
		t.Fatal("skip_provision dropped")
	}
}

func TestProvisionRunID_ReusesAnUnfinishedRun(t *testing.T) {
	dir := t.TempDir()
	fresh := provisionRunID(dir)
	if fresh == "" {
		t.Fatal("no run id")
	}
	if err := writeProvisionReport(dir, &provision.Report{RunID: "abc"}); err != nil {
		t.Fatal(err)
	}
	if got := provisionRunID(dir); got != "abc" {
		t.Fatalf("unfinished run: got %q, want abc", got)
	}
	if err := writeProvisionReport(dir, &provision.Report{RunID: "abc", FinishedAt: "2026-12-05T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if got := provisionRunID(dir); got == "abc" || got == "" {
		t.Fatalf("finished run: got %q, want a new id", got)
	}
}
