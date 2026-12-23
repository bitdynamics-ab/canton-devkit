package verify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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
	apart      int
	unhosted   int
	unvetted   int
}

func (l *fakeLedger) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::" + ns}, nil
}

func (l *fakeLedger) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	if l.apart > 0 {
		l.apart--
		return nil, nil
	}
	return l.syncs, nil
}

func (l *fakeLedger) ConnectedSynchronizersFor(_ context.Context, party string) ([]ledger.ConnectedSynchronizer, error) {
	if l.unhosted > 0 {
		l.unhosted--
		return []ledger.ConnectedSynchronizer{{ID: "global::1"}}, nil
	}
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
	return nil, status.Error(codes.NotFound, "USER_NOT_FOUND")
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
	if l.unvetted > 0 {
		l.unvetted--
		return nil, nil
	}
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
	missing int
}

func (w *fakeWallet) Balance(context.Context) (string, error) {
	if w.missing > 0 {
		w.missing--
		return "", provision.Pending("the wallet has not started yet")
	}
	return w.balance, nil
}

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

func labPlan(dar string) *types.LocalNetConfigPlan {
	return &types.LocalNetConfigPlan{
		Synchronizers: []types.LocalNetConfigSynchronizer{
			{Name: "global", Alias: "global"},
			{Name: "app", Alias: "app-synchronizer"},
		},
		Nodes: []types.LocalNetConfigNode{
			{Name: "sv", Kind: localnetconfig.NodeKindSV},
			{Name: "alpha", Kind: localnetconfig.NodeKindValidator, Synchronizers: []types.LocalNetConfigConnection{{Synchronizer: "global"}, {Synchronizer: "app"}}},
		},
		Parties: []types.LocalNetConfigPartyPlan{{Node: "alpha", Hint: "issuer", Amulets: "100"}},
		Users:   []types.LocalNetConfigUserPlan{{Node: "alpha", ID: "issuer-app", PrimaryParty: "issuer", Rights: []string{"CanReadAs"}}},
		Packages: []types.LocalNetConfigPackagePlan{
			{Name: "token", Source: "dar", Path: dar, UploadTo: []string{"alpha"}},
		},
		Vetting: []types.LocalNetConfigVetCell{{Package: "token", Node: "alpha", Synchronizer: "global"}},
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
	dar := filepath.Join(t.TempDir(), "token.dar")
	if err := os.WriteFile(dar, []byte("dar"), 0o644); err != nil {
		t.Fatal(err)
	}
	return runPlan(t, labPlan(dar), c, o)
}

func runPlan(t *testing.T, plan *types.LocalNetConfigPlan, c *fakeClients, o Options) map[string]check.Outcome {
	t.Helper()
	if o.OpenDAR == nil {
		o.OpenDAR = openDAR
	}
	checks, err := New(plan, c, o).Checks(context.Background())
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
		"declared.vetting.token.alpha.app":    {types.CheckWarn, "vetted on app-synchronizer, which the LocalNet config does not declare"},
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
	if r := got["declared.vetting.token.alpha.global"].Remediation; len(r) != 0 {
		t.Errorf("remediation of a missing vetting %v", r)
	}
	const unvet = "Declare the vetting of token in the file, or revoke it on app-synchronizer with the Admin API of alpha."
	if r := got["declared.vetting.token.alpha.app"].Remediation; len(r) != 1 || r[0] != unvet {
		t.Errorf("remediation of an undeclared vetting %v", r)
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

func TestChecks_NamesTheCommandThatUnvetsOnTheOnlySynchronizer(t *testing.T) {
	plan := labPlan(filepath.Join(t.TempDir(), "token.dar"))
	if err := os.WriteFile(plan.Packages[0].Path, []byte("dar"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan.Vetting = nil
	c := healthy()
	c.ledger.syncs = c.ledger.syncs[:1]
	o := runPlan(t, plan, c, Options{Instance: "lab"})["declared.vetting.token.alpha.global"]
	if want := []string{"canton-devkit localnet dar remove main --instance lab --participant alpha"}; o.Status != types.CheckWarn || !slices.Equal(o.Remediation, want) {
		t.Errorf("%s %q, remediation %v", o.Status, o.Message, o.Remediation)
	}
}

func TestChecks_ADependencyOfADeclaredPackageIsNotUndeclared(t *testing.T) {
	dir := t.TempDir()
	plan := labPlan(filepath.Join(dir, "token.dar"))
	plan.Packages = append(plan.Packages, types.LocalNetConfigPackagePlan{Name: "app", Source: "dar", Path: filepath.Join(dir, "app.dar"), UploadTo: []string{"alpha"}})
	plan.Vetting = append(plan.Vetting, types.LocalNetConfigVetCell{Package: "app", Node: "alpha", Synchronizer: "app"})
	for _, p := range plan.Packages {
		if err := os.WriteFile(p.Path, []byte("dar"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	open := func(uses string) func(string) (provision.DAR, error) {
		return func(path string) (provision.DAR, error) {
			if filepath.Base(path) == "app.dar" {
				return provision.DAR{Name: "app", Main: "app", Packages: []string{"app", uses}}, nil
			}
			return openDAR(path)
		}
	}
	c := healthy()
	c.ledger.vetted["app::1"] = vet("app", "main", "lib")
	const id = "declared.vetting.token.alpha.app"
	if o := runPlan(t, plan, c, Options{StrictVetting: true, OpenDAR: open("main")})[id]; o.Status != types.CheckPass || o.Message != "vetted on app-synchronizer as a dependency of app" {
		t.Errorf("a dependency = %s %q", o.Status, o.Message)
	}
	if o := runPlan(t, plan, c, Options{StrictVetting: true, OpenDAR: open("lib")})[id]; o.Status != types.CheckFail || len(o.Remediation) != 1 {
		t.Errorf("no dependency = %s %q", o.Status, o.Message)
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

func TestChecks_AWalletUserOfAnotherPartyCannotHoldTheDeclaredBalance(t *testing.T) {
	c := healthy()
	c.ledger.users = map[string]*adminv2.User{
		"issuer-app": {Id: "issuer-app", PrimaryParty: "desk::" + ns},
		"issuer":     {Id: "issuer", PrimaryParty: "treasury::" + ns},
	}
	got := run(t, c, Options{})
	if o := got["declared.wallet.alpha.issuer-app"]; o.Status != types.CheckPass || o.Message != "issuer-app is onboarded for desk::"+ns {
		t.Errorf("wallet = %s %q", o.Status, o.Message)
	}
	if o := got["declared.balance.alpha.issuer"]; o.Status != types.CheckFail || o.Message != "cannot find the wallet of issuer" || !strings.Contains(o.Detail, "user issuer exists with primary party treasury::"+ns) {
		t.Errorf("balance = %s %q (%s)", o.Status, o.Message, o.Detail)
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
		if o.Status != types.CheckFail || o.Message != "cannot reach alpha" {
			t.Errorf("%s with the node down = %s %q", id, o.Status, o.Message)
		}
	}

	broken := run(t, healthy(), Options{OpenDAR: func(string) (provision.DAR, error) { return provision.DAR{}, errors.New("no such file") }})
	if o := broken["declared.package.token.alpha"]; o.Status != types.CheckFail || len(o.Remediation) != 1 || !strings.Contains(o.Detail, "token.dar: no such file") {
		t.Errorf("unreadable DAR = %+v", o)
	}
}

func TestChecks_WaitForConnectionsAndWalletsOnlyWhenAsked(t *testing.T) {
	starting := func(tries int) *fakeClients {
		c := healthy()
		c.ledger.apart, c.wallet.missing = tries, tries
		return c
	}
	wait := provision.RetryPolicy{Initial: time.Millisecond, Max: time.Millisecond, Budget: time.Minute, Call: time.Minute}
	for id, o := range run(t, starting(3), Options{Wait: wait}) {
		if o.Status != types.CheckPass {
			t.Errorf("%s while waiting = %s %q (%s)", id, o.Status, o.Message, o.Detail)
		}
	}
	short := wait
	short.Budget = 20 * time.Millisecond
	for what, got := range map[string]map[string]check.Outcome{
		"asked once":     run(t, starting(1), Options{}),
		"never starting": run(t, starting(1_000_000), Options{Wait: short}),
	} {
		for id, message := range map[string]string{
			"declared.connection.alpha.app": "not connected to app-synchronizer",
			"declared.balance.alpha.issuer": "cannot read the balance of issuer-app",
		} {
			if o := got[id]; o.Status != types.CheckFail || o.Message != message {
				t.Errorf("%s: %s = %s %q (%s)", what, id, o.Status, o.Message, o.Detail)
			}
		}
	}
}

func TestChecks_PartiesAndVettingSettleOnlyWhenAsked(t *testing.T) {
	const party, vetting = "declared.party.alpha.issuer", "declared.vetting.token.alpha.global"
	late := func(tries int) *fakeClients {
		c := healthy()
		c.ledger.unhosted, c.ledger.unvetted = tries, tries
		return c
	}
	settle := provision.RetryPolicy{Initial: time.Millisecond, Max: time.Millisecond, Budget: time.Minute, Call: time.Minute}
	for id, o := range run(t, late(3), Options{Settle: settle}) {
		if o.Status != types.CheckPass {
			t.Errorf("%s = %s %q (%s)", id, o.Status, o.Message, o.Detail)
		}
	}
	short := settle
	short.Budget = 20 * time.Millisecond
	for what, got := range map[string]map[string]check.Outcome{
		"asked once":   run(t, late(1), Options{Wait: settle}),
		"never hosted": run(t, late(1_000_000), Options{Settle: short}),
	} {
		for id, message := range map[string]string{
			party:   "issuer is not on app-synchronizer",
			vetting: "2 of 2 packages are not vetted on global",
		} {
			if o := got[id]; o.Status != types.CheckFail || o.Message != message {
				t.Errorf("%s: %s = %s %q (%s)", what, id, o.Status, o.Message, o.Detail)
			}
		}
	}
}

func TestChecks_AnUnconnectedSynchronizerIsNotWaitedFor(t *testing.T) {
	c := healthy()
	c.ledger.syncs = c.ledger.syncs[1:]
	c.ledger.vetted = nil
	forever := provision.RetryPolicy{Initial: time.Hour, Max: time.Hour, Budget: 2 * time.Hour, Call: time.Hour}
	got := run(t, c, Options{Settle: forever})
	for id, message := range map[string]string{
		"declared.party.alpha.issuer":         "issuer is not on global",
		"declared.vetting.token.alpha.global": "alpha is not connected to global",
	} {
		if o := got[id]; o.Status != types.CheckFail || o.Message != message {
			t.Errorf("%s = %s %q (%s)", id, o.Status, o.Message, o.Detail)
		}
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

func TestChecks_APackageWhoseSourceIsGoneIsCheckedByItsRecordedIDs(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone", "token.dar")
	unreadable := func(string) (provision.DAR, error) { return provision.DAR{}, errors.New("must not be opened") }
	recorded := map[string][]localnetconfig.ProvisionedDAR{"token": {{Name: "token", MainPackageID: "main", PackageIDs: []string{"main", "dep"}}}}
	const uploaded, vetted, undeclared = "declared.package.token.alpha", "declared.vetting.token.alpha.global", "declared.vetting.token.alpha.app"

	got := runPlan(t, labPlan(gone), healthy(), Options{OpenDAR: unreadable, Provisioned: recorded})
	for id, says := range map[string]string{
		uploaded:   "1 DAR uploaded; " + gone + " is gone",
		vetted:     "2 packages vetted on global; " + gone + " is gone",
		undeclared: "not vetted on app-synchronizer, as declared",
	} {
		if o := got[id]; o.Status != types.CheckPass || !strings.HasPrefix(o.Message, says) {
			t.Errorf("%s = %s %q (%s), want %q", id, o.Status, o.Message, o.Detail, says)
		}
	}

	c := healthy()
	c.ledger.registered, c.ledger.vetted = nil, nil
	got = runPlan(t, labPlan(gone), c, Options{Instance: "lab", OpenDAR: unreadable, Provisioned: recorded})
	if o := got[uploaded]; o.Status != types.CheckFail || o.Message != "not uploaded: token (main)" || len(o.Remediation) != 1 || !strings.Contains(o.Remediation[0], "Put "+gone+" back") {
		t.Errorf("a package that is not there = %+v", o)
	}
	if o := got[vetted]; o.Status != types.CheckFail || len(o.Remediation) != 1 || !strings.Contains(o.Remediation[0], "Put "+gone+" back") {
		t.Errorf("a package that is not vetted = %+v", o)
	}

	got = runPlan(t, labPlan(gone), healthy(), Options{OpenDAR: unreadable})
	for _, id := range []string{uploaded, vetted, undeclared} {
		if o := got[id]; o.Status != types.CheckFail || !strings.Contains(o.Detail, gone+" is gone") {
			t.Errorf("without recorded IDs %s = %s %q (%s)", id, o.Status, o.Message, o.Detail)
		}
	}
}

func TestChecks_KeepTokensOutOfTheReport(t *testing.T) {
	const token = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJvcHMifQ.c2lnbmF0dXJl"
	leak := errors.New("rejected Authorization: Bearer " + token)
	c := healthy()
	c.ledgerErr, c.validator.ready = leak, leak
	for id, o := range run(t, c, Options{}) {
		if strings.Contains(o.Message+o.Detail, token) {
			t.Errorf("%s shows the token: %s (%s)", id, o.Message, o.Detail)
		}
	}
}

func TestRepairedByProvisioning_NotForANodeThatIsNotReady(t *testing.T) {
	for id, failing := range map[string]bool{
		"declared.validator.alpha":            false,
		"declared.connection.alpha.app":       false,
		"declared.party.alpha.issuer":         true,
		"declared.user.alpha.issuer-app":      true,
		"declared.wallet.alpha.issuer-app":    true,
		"declared.balance.alpha.issuer":       true,
		"declared.package.token.alpha":        true,
		"declared.vetting.token.alpha.global": true,
	} {
		if got := RepairedByProvisioning(id, check.Fail("missing")); got != failing {
			t.Errorf("%s: %v, want %v", id, got, failing)
		}
		if RepairedByProvisioning(id, unreachable("alpha", errors.New("refused"))) || RepairedByProvisioning(id, check.Warn("holds 40")) {
			t.Errorf("%s: provisioning repairs neither an unreachable node nor a warning", id)
		}
	}
}
