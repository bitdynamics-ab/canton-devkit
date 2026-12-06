package verify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const ns = "alpha::1220"

type fakeLedger struct {
	provision.Ledger
	syncs      []ledger.ConnectedSynchronizer
	partySyncs map[string][]string
	users      map[string]*adminv2.User
	rights     map[string][]string
	registered map[string]bool
	vetted     map[string][]*lapiv2.VettedPackage
	vetCalls   int
}

func (l *fakeLedger) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::" + ns}, nil
}

func (l *fakeLedger) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return l.syncs, nil
}

func (l *fakeLedger) ConnectedSynchronizersFor(_ context.Context, party string) ([]ledger.ConnectedSynchronizer, error) {
	var out []ledger.ConnectedSynchronizer
	for _, id := range l.partySyncs[party] {
		out = append(out, ledger.ConnectedSynchronizer{ID: id})
	}
	return out, nil
}

func (l *fakeLedger) GetParties(_ context.Context, ids []string) ([]*adminv2.PartyDetails, error) {
	var out []*adminv2.PartyDetails
	for _, id := range ids {
		if _, ok := l.partySyncs[id]; ok {
			out = append(out, &adminv2.PartyDetails{Party: id, IsLocal: true})
		}
	}
	return out, nil
}

func (l *fakeLedger) GetUser(_ context.Context, id string) (*adminv2.User, error) {
	if u := l.users[id]; u != nil {
		return u, nil
	}
	return nil, errors.New("USER_NOT_FOUND")
}

func (l *fakeLedger) UserRights(_ context.Context, id string) ([]string, error) {
	return l.rights[id], nil
}

func (l *fakeLedger) GetPackageStatus(_ context.Context, id string) (*lapiv2.GetPackageStatusResponse, error) {
	st := lapiv2.PackageStatus_PACKAGE_STATUS_UNSPECIFIED
	if l.registered[id] {
		st = lapiv2.PackageStatus_PACKAGE_STATUS_REGISTERED
	}
	return &lapiv2.GetPackageStatusResponse{PackageStatus: st}, nil
}

func (l *fakeLedger) ListVettedPackages(_ context.Context, f ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	l.vetCalls++
	var out []*lapiv2.VettedPackages
	for sync, pkgs := range l.vetted {
		out = append(out, &lapiv2.VettedPackages{ParticipantId: f.ParticipantIDs[0], SynchronizerId: sync, Packages: pkgs})
	}
	out = append(out, &lapiv2.VettedPackages{ParticipantId: "participant::other", SynchronizerId: "global::1", Packages: vet("dep")})
	return out, nil
}

type fakeValidator struct {
	provision.Validator
	ready   error
	wallets []string
}

func (v *fakeValidator) Ready(context.Context) error { return v.ready }

func (v *fakeValidator) WalletUsers(context.Context) ([]string, error) { return v.wallets, nil }

type fakeWallet struct {
	provision.Wallet
	balance string
}

func (w *fakeWallet) Balance(context.Context) (string, error) { return w.balance, nil }

type fakeClients struct {
	ledger    *fakeLedger
	ledgerErr error
	validator *fakeValidator
	wallet    *fakeWallet
}

func (c *fakeClients) Ledger(context.Context, string) (provision.Ledger, error) {
	if c.ledgerErr != nil {
		return nil, c.ledgerErr
	}
	return c.ledger, nil
}

func (c *fakeClients) Validator(string) (provision.Validator, error) { return c.validator, nil }

func (c *fakeClients) Wallet(string, string) (provision.Wallet, error) { return c.wallet, nil }

func vet(ids ...string) []*lapiv2.VettedPackage {
	var out []*lapiv2.VettedPackage
	for _, id := range ids {
		out = append(out, &lapiv2.VettedPackage{PackageId: id})
	}
	return out
}

func labPlan() *types.TopologyPlan {
	return &types.TopologyPlan{
		Synchronizers: []types.TopologySynchronizer{
			{Name: "global", Alias: "global"},
			{Name: "app", Alias: "app-synchronizer"},
		},
		Nodes: []types.TopologyNode{
			{Name: "sv", Kind: topology.NodeKindSV},
			{Name: "alpha", Kind: topology.NodeKindValidator, Synchronizers: []types.TopologyConnection{{Synchronizer: "global"}, {Synchronizer: "app"}}},
		},
		Parties: []types.TopologyPartyPlan{{Node: "alpha", Hint: "issuer", Amulets: "100"}},
		Users:   []types.TopologyUserPlan{{Node: "alpha", ID: "issuer-app", PrimaryParty: "issuer", Rights: []string{"CanReadAs"}}},
		Packages: []types.TopologyPackagePlan{
			{Name: "token", Source: "dar", Path: "/lab/token.dar", UploadTo: []string{"alpha"}},
		},
		Vetting: []types.TopologyVetCell{{Package: "token", Node: "alpha", Synchronizer: "global"}},
	}
}

func healthy() *fakeClients {
	issuer := "issuer::" + ns
	return &fakeClients{
		ledger: &fakeLedger{
			syncs:      []ledger.ConnectedSynchronizer{{Alias: "global", ID: "global::1"}, {Alias: "app-synchronizer", ID: "app::1"}},
			partySyncs: map[string][]string{issuer: {"global::1", "app::1"}},
			users:      map[string]*adminv2.User{"issuer-app": {Id: "issuer-app", PrimaryParty: issuer}},
			rights:     map[string][]string{"issuer-app": {"CanActAs " + issuer, "CanReadAs " + issuer, "ParticipantAdmin"}},
			registered: map[string]bool{"main": true},
			vetted:     map[string][]*lapiv2.VettedPackage{"global::1": vet("main", "dep")},
		},
		validator: &fakeValidator{wallets: []string{"issuer-app"}},
		wallet:    &fakeWallet{balance: "100.0000000000"},
	}
}

func openDAR(string) (provision.DAR, error) {
	return provision.DAR{Name: "token", Main: "main", Packages: []string{"main", "dep"}}, nil
}

func run(t *testing.T, c *fakeClients, o Options) map[string]check.Outcome {
	t.Helper()
	if o.OpenDAR == nil {
		o.OpenDAR = openDAR
	}
	checks, err := New(labPlan(), c, o).Checks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]check.Outcome{}
	for _, ch := range checks {
		if !slices.Equal(ch.Needs, o.Needs) || ch.Suite != "declared" {
			t.Fatalf("%s: needs %v, suite %s", ch.ID, ch.Needs, ch.Suite)
		}
		out[ch.ID] = ch.Run(context.Background())
	}
	return out
}

func TestChecks_DeclaresOneCheckPerDeclaredThing(t *testing.T) {
	got := run(t, healthy(), Options{Needs: []string{"registry.state"}})
	var ids []string
	for id := range got {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	want := []string{
		"declared.balance.alpha.issuer",
		"declared.connection.alpha.app",
		"declared.connection.alpha.global",
		"declared.package.token.alpha",
		"declared.party.alpha.issuer",
		"declared.user.alpha.issuer-app",
		"declared.validator.alpha",
		"declared.vetting.token.alpha.app",
		"declared.vetting.token.alpha.global",
		"declared.wallet.alpha.issuer-app",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("ids\n got %v\nwant %v", ids, want)
	}
	for id, o := range got {
		if o.Status != types.CheckPass {
			t.Errorf("%s: %s %s (%s)", id, o.Status, o.Message, o.Detail)
		}
	}
	if m := got["declared.party.alpha.issuer"].Message; m != "issuer::"+ns+" on global, app-synchronizer" {
		t.Errorf("party message %q", m)
	}
	if m := got["declared.balance.alpha.issuer"].Message; m != "holds 100, at least 100" {
		t.Errorf("balance message %q", m)
	}
	if m := got["declared.vetting.token.alpha.app"].Message; m != "not vetted on app-synchronizer, as declared" {
		t.Errorf("undeclared vetting message %q", m)
	}
}

func TestChecks_ReportWhatDiffersFromTheDeclaration(t *testing.T) {
	c := healthy()
	issuer := "issuer::" + ns
	c.ledger.partySyncs[issuer] = []string{"global::1"}
	c.ledger.rights["issuer-app"] = []string{"CanActAs " + issuer}
	c.ledger.registered = map[string]bool{}
	c.ledger.vetted = map[string][]*lapiv2.VettedPackage{"global::1": vet("main"), "app::1": vet("main", "dep")}
	c.validator.wallets = nil
	c.wallet.balance = "40.5"

	got := run(t, c, Options{Instance: "lab"})
	for id, want := range map[string]struct {
		status  types.CheckStatus
		message string
	}{
		"declared.party.alpha.issuer":         {types.CheckFail, "issuer is not on app-synchronizer"},
		"declared.user.alpha.issuer-app":      {types.CheckFail, "1 declared right is missing"},
		"declared.wallet.alpha.issuer-app":    {types.CheckFail, "issuer-app has no wallet on alpha"},
		"declared.balance.alpha.issuer":       {types.CheckWarn, "holds 40.5, declared at least 100"},
		"declared.package.token.alpha":        {types.CheckFail, "not uploaded: token (main)"},
		"declared.vetting.token.alpha.global": {types.CheckFail, "1 of 2 packages are not vetted on global"},
		"declared.vetting.token.alpha.app":    {types.CheckWarn, "vetted on app-synchronizer, which the topology does not declare"},
		"declared.connection.alpha.app":       {types.CheckPass, "connected to app-synchronizer"},
	} {
		o := got[id]
		if o.Status != want.status || o.Message != want.message {
			t.Errorf("%s = %s %q, want %s %q", id, o.Status, o.Message, want.status, want.message)
		}
	}
	if d := got["declared.user.alpha.issuer-app"].Detail; d != "CanReadAs "+issuer {
		t.Errorf("user detail %q", d)
	}
	if r := got["declared.vetting.token.alpha.global"].Remediation; len(r) != 1 || r[0] != "canton-devkit localnet dar vet main --instance lab --participant alpha --synchronizer global" {
		t.Errorf("vetting remediation %v", r)
	}
	if c.ledger.vetCalls != 1 {
		t.Errorf("listed the vetted packages %d times, want once per package and node", c.ledger.vetCalls)
	}

	strict := run(t, c, Options{StrictBalances: true, StrictVetting: true})
	for _, id := range []string{"declared.balance.alpha.issuer", "declared.vetting.token.alpha.app"} {
		if strict[id].Status != types.CheckFail {
			t.Errorf("strict %s = %s", id, strict[id].Status)
		}
	}
}

func TestChecks_AnotherPrimaryPartyWarnsAndTheRightsAreStillChecked(t *testing.T) {
	c := healthy()
	issuer := "issuer::" + ns
	c.ledger.users["issuer-app"] = &adminv2.User{Id: "issuer-app", PrimaryParty: "treasury::" + ns}

	o := run(t, c, Options{})["declared.user.alpha.issuer-app"]
	if want := "primary party is treasury::" + ns + ", want " + issuer + "; provisioning keeps an existing user's primary party"; o.Status != types.CheckWarn || o.Message != want {
		t.Errorf("= %s %q, want warn %q", o.Status, o.Message, want)
	}

	c.ledger.rights["issuer-app"] = []string{"CanActAs " + issuer}
	o = run(t, c, Options{})["declared.user.alpha.issuer-app"]
	if o.Status != types.CheckFail || o.Message != "1 declared right is missing" || o.Detail != "CanReadAs "+issuer {
		t.Errorf("with a missing right = %s %q (%s)", o.Status, o.Message, o.Detail)
	}
}

func TestChecks_MissingThingsAndUnreachableNodes(t *testing.T) {
	c := healthy()
	c.ledger.syncs = c.ledger.syncs[:1]
	delete(c.ledger.partySyncs, "issuer::"+ns)
	delete(c.ledger.users, "issuer-app")
	c.validator.ready = errors.New("503")
	got := run(t, c, Options{})
	for id, msg := range map[string]string{
		"declared.validator.alpha":         "the validator app is not ready",
		"declared.connection.alpha.app":    "not connected to app-synchronizer",
		"declared.party.alpha.issuer":      "issuer is not hosted on alpha",
		"declared.user.alpha.issuer-app":   "user issuer-app not found",
		"declared.vetting.token.alpha.app": "not vetted on app-synchronizer, as declared",
	} {
		if got[id].Message != msg {
			t.Errorf("%s = %q, want %q", id, got[id].Message, msg)
		}
	}
	if d := got["declared.connection.alpha.app"].Detail; d != "connected: global" {
		t.Errorf("connection detail %q", d)
	}

	down := healthy()
	down.ledgerErr = errors.New("connection refused")
	for id, o := range run(t, down, Options{}) {
		if strings.HasPrefix(id, "declared.wallet.") || strings.HasPrefix(id, "declared.balance.") {
			continue
		}
		if o.Status != types.CheckFail || (o.Message != "cannot reach alpha" && !strings.HasPrefix(o.Message, "cannot list")) {
			t.Errorf("%s with the node down = %s %q", id, o.Status, o.Message)
		}
	}

	broken := run(t, healthy(), Options{OpenDAR: func(string) (provision.DAR, error) { return provision.DAR{}, errors.New("no such file") }})
	if o := broken["declared.package.token.alpha"]; o.Status != types.CheckFail || len(o.Remediation) != 1 || !strings.Contains(o.Detail, "/lab/token.dar") {
		t.Errorf("unreadable DAR = %+v", o)
	}
}

func TestChecks_VettingHonoursTheValidityWindow(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	c := healthy()
	c.ledger.vetted = map[string][]*lapiv2.VettedPackage{"global::1": {
		{PackageId: "main", ValidUntilExclusive: timestamppb.New(now)},
		{PackageId: "dep", ValidFromInclusive: timestamppb.New(now.Add(-time.Hour))},
	}}
	got := run(t, c, Options{Now: func() time.Time { return now }})
	if o := got["declared.vetting.token.alpha.global"]; o.Status != types.CheckFail || o.Message != "1 of 2 packages are not vetted on global" {
		t.Fatalf("expired vetting = %s %q", o.Status, o.Message)
	}
	c.ledger.vetted["global::1"][0].ValidUntilExclusive = timestamppb.New(now.Add(time.Minute))
	c.ledger.vetted["global::1"][1].ValidFromInclusive = timestamppb.New(now.Add(time.Minute))
	got = run(t, c, Options{Now: func() time.Time { return now }})
	if o := got["declared.vetting.token.alpha.global"]; o.Message != "1 of 2 packages are not vetted on global" {
		t.Fatalf("not-yet-valid vetting = %s %q", o.Status, o.Message)
	}
}
