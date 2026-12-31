package provision

import (
	"context"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile/darfiletest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network/networktest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const lab = `version: 1
name: lab
spliceVersion: 0.11.0
dedicatedSynchronizers: {settlement: {alias: settle}}
validators:
  - name: bank
    synchronizers: [{name: settlement}]
    parties: [{hint: alice, amulets: "1000"}, {hint: treasury, amulets: "250.5"}]
    users:
      - {id: alice-app, primaryParty: alice, rights: [CanReadAs], parties: [{hint: vault, rights: [CanReadAs]}]}
      - {id: ops, rights: [ParticipantAdmin, CanActAsAnyParty]}
  - name: exchange
    parties: [{hint: bob}]
packages:
  - {dar: assets.dar, uploadTo: [bank, exchange], vet: {global: [exchange], settlement: [bank]}}
`

type fixture struct {
	plan     *types.LocalNetConfigPlan
	dars     DARs
	net      networktest.Network
	bank     *networktest.Node
	exchange *networktest.Node
	packages []string
}

func newFixture(t *testing.T, yaml string) *fixture {
	t.Helper()
	dir := t.TempDir()
	mainID, depID := darfiletest.Write(t, filepath.Join(dir, "assets.dar"))
	f := &fixture{plan: planOf(t, yaml, dir), bank: networktest.New("bank", "global", "settle"), exchange: networktest.New("exchange", "global"), packages: []string{mainID, depID}}
	f.net = networktest.Network{"bank": f.bank, "exchange": f.exchange}
	for _, n := range f.net {
		n.PackagesOf = func([]byte) []string { return f.packages }
	}
	dars, err := Prepare(context.Background(), f.plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.dars = dars
	return f
}

func planOf(t *testing.T, yaml, dir string) *types.LocalNetConfigPlan {
	t.Helper()
	file, issues := localnetconfig.Parse([]byte(yaml))
	plan, more := localnetconfig.NewPlan(file, localnetconfig.PlanInput{Dirs: []string{dir}})
	for _, i := range append(issues, more...) {
		if i.Severity == localnetconfig.SeverityError {
			t.Fatalf("%s: %s", i.Path, i.Message)
		}
	}
	return plan
}

func (f *fixture) apply() (Result, error) {
	return Apply(context.Background(), f.plan, f.dars, f.net, Options{Retry: networktest.Retry})
}

func (f *fixture) mustApply(t *testing.T) Result {
	t.Helper()
	r, err := f.apply()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wantBalance(t *testing.T, n *networktest.Node, user, want string) {
	t.Helper()
	target, _ := new(big.Rat).SetString(want)
	if got := n.Wallets[user]; got == nil || got.Cmp(target) != 0 {
		t.Errorf("balance of %s = %v, want %s", user, got, want)
	}
}

func TestApply_CreatesWhatTheFileDeclares(t *testing.T) {
	f := newFixture(t, lab)
	if r := f.mustApply(t); r.Created != 10 || r.Updated != 2 || r.Kept != 0 {
		t.Errorf("result = %s", r)
	}
	for _, hint := range []string{"alice", "treasury", "vault"} {
		if got := f.bank.Parties[hint+"::bank"]; !slices.Equal(got, []string{"global::id", "settle::id"}) {
			t.Errorf("%s is on %v", hint, got)
		}
	}
	if got := f.exchange.Parties["bob::exchange"]; !slices.Equal(got, []string{"global::id"}) {
		t.Errorf("bob is on %v", got)
	}
	app := f.bank.Users["alice-app"]
	if want := []network.Right{{Kind: "CanActAs", Party: "alice::bank"}, {Kind: "CanReadAs", Party: "alice::bank"}, {Kind: "CanReadAs", Party: "vault::bank"}}; app.Primary != "alice::bank" || !slices.Equal(app.Rights, want) {
		t.Errorf("alice-app = %+v", app)
	}
	if want := []network.Right{{Kind: "ParticipantAdmin"}, {Kind: "CanActAsAnyParty"}}; !slices.Equal(f.bank.Users["ops"].Rights, want) {
		t.Errorf("ops = %+v", f.bank.Users["ops"])
	}
	wantBalance(t, f.bank, "alice-app", "1000")
	wantBalance(t, f.bank, "treasury", "250.5")
	if len(f.bank.Wallets) != 2 {
		t.Errorf("wallets = %v", f.bank.Wallets)
	}
	for _, id := range f.packages {
		if !f.bank.Vetted["settle::id"][id] || f.bank.Vetted["global::id"][id] || !f.exchange.Vetted["global::id"][id] {
			t.Errorf("vetting: bank %v, exchange %v", f.bank.Vetted, f.exchange.Vetted)
		}
	}
}

func TestApply_ASecondRunChangesNothing(t *testing.T) {
	f := newFixture(t, lab)
	f.mustApply(t)
	for _, n := range f.net {
		clear(n.Calls)
	}
	if r := f.mustApply(t); r.Kept != 12 || r.Created+r.Updated != 0 {
		t.Errorf("result = %s", r)
	}
	for _, n := range f.net {
		for _, method := range []string{"AllocateParty", "CreateUser", "GrantRights", "OnboardWallet", "Tap", "UploadDAR", "VetPackages"} {
			if n.Calls[method] > 0 {
				t.Errorf("%s: %s called again", n.Name, method)
			}
		}
	}
}

func TestApply_FinishesAnInterruptedRun(t *testing.T) {
	f := newFixture(t, lab)
	f.bank.Fail["VetPackages"] = []error{status.Error(codes.InvalidArgument, "no")}
	if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "vetting of assets for settlement on bank") {
		t.Fatalf("err = %v", err)
	}
	f.bank.Parties["alice::bank"] = []string{"global::id"}
	f.bank.Users["alice-app"].Rights = nil
	f.bank.Wallets["treasury"] = big.NewRat(50, 1)
	if r := f.mustApply(t); r.Created != 1 || r.Updated != 3 {
		t.Errorf("result = %s", r)
	}
	wantBalance(t, f.bank, "treasury", "250.5")
	if len(f.bank.Parties["alice::bank"]) != 2 || len(f.bank.Users["alice-app"].Rights) != 3 {
		t.Errorf("alice on %v with %v", f.bank.Parties["alice::bank"], f.bank.Users["alice-app"].Rights)
	}
}

func TestApply_RetriesOnlyWhatCanSucceedLater(t *testing.T) {
	f := newFixture(t, lab)
	f.bank.Fail["AllocateParty"] = []error{status.Error(codes.Unavailable, "down"), context.DeadlineExceeded}
	f.bank.Fail["OnboardWallet"] = []error{&network.HTTPError{Status: 503}}
	f.bank.TapsShowAfter = 3
	f.mustApply(t)
	if f.bank.Calls["Tap"] != 2 {
		t.Errorf("tapped %d times for two parties", f.bank.Calls["Tap"])
	}

	for name, failure := range map[string]error{"refused": status.Error(codes.InvalidArgument, "no"), "unknown": errors.New("something else"), "HTTP 400": &network.HTTPError{Status: 400}} {
		f := newFixture(t, lab)
		f.bank.Fail["CreateUser"] = []error{failure}
		if _, err := f.apply(); !errors.Is(err, failure) || f.bank.Calls["CreateUser"] != 1 {
			t.Errorf("%s: err = %v after %d calls", name, err, f.bank.Calls["CreateUser"])
		}
	}
}

func TestApply_GivesUp(t *testing.T) {
	f := newFixture(t, lab)
	delete(f.bank.Synchronizers, "settle")
	if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "bank is not connected to settle yet") {
		t.Errorf("a missing connection: %v", err)
	}

	f = newFixture(t, lab)
	f.bank.TapsShowAfter = 1_000_000
	if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "does not show in the balance yet") || f.bank.Calls["Tap"] != 1 {
		t.Errorf("a tap that never shows: %v after %d taps", err, f.bank.Calls["Tap"])
	}
}

func TestApply_FundsSmallBalances(t *testing.T) {
	for _, amulets := range []string{"0.0000000001", "0.000001", "0.0000011"} {
		f := newFixture(t, strings.Replace(lab, `amulets: "1000"`, `amulets: "`+amulets+`"`, 1))
		f.bank.TapsShowAfter = 2
		f.mustApply(t)
		target, _ := new(big.Rat).SetString(amulets)
		if got := f.bank.Wallets["alice-app"]; got.Cmp(target) < 0 || f.bank.Calls["Tap"] != 2 {
			t.Errorf("%s: balance = %s after %d taps for two parties", amulets, got.FloatString(10), f.bank.Calls["Tap"])
		}
	}
}

func TestReached_AllowsForRounding(t *testing.T) {
	for _, tc := range []struct {
		balance, target string
		want            bool
	}{
		{"999.9999999", "1000", true},
		{"999.9999", "1000", false},
		{"0", "0.0000000001", false},
		{"0", "0.000001", false},
	} {
		balance, _ := new(big.Rat).SetString(tc.balance)
		target, _ := new(big.Rat).SetString(tc.target)
		if got := Reached(balance, target); got != tc.want {
			t.Errorf("Reached(%s, %s) = %v", tc.balance, tc.target, got)
		}
	}
}

func TestApply_AnExistingUserKeepsItsPrimaryParty(t *testing.T) {
	f := newFixture(t, lab)
	f.bank.Users["alice-app"] = &networktest.User{Primary: "other::bank"}
	r := f.mustApply(t)
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "keeps its primary party (other::bank)") {
		t.Errorf("notes = %v", r.Notes)
	}
	if f.bank.Users["alice-app"].Primary != "other::bank" || f.bank.Wallets["alice-app"] != nil {
		t.Error("the existing user was changed")
	}
	wantBalance(t, f.bank, "alice", "1000")

	f = newFixture(t, lab)
	f.bank.Users["treasury"] = &networktest.User{Primary: "other::bank"}
	if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "declare a new user with primaryParty: treasury") {
		t.Errorf("funding through a user of another party: %v", err)
	}
}

func TestApply_ExplainsAChangeWithoutANewVersion(t *testing.T) {
	const other = "1753c59e969ae6ad6e3730b7dd3a85252fade309ec36a5cdb19145c511123956"
	refused := func(ids ...string) error {
		return status.Errorf(codes.InvalidArgument, "KNOWN_PACKAGE_VERSION(8,80a997a0): Tried to vet two packages with the same name and version: %s.", strings.Join(ids, " and "))
	}
	for name, tc := range map[string]struct {
		cause     func(mainID, stdlibID string) error
		explained bool
	}{
		"a package of the file":        {func(mainID, _ string) error { return refused(other, mainID) }, true},
		"the main package comes first": {func(mainID, stdlibID string) error { return refused(stdlibID, mainID) }, true},
		"the standard library":         {func(_, stdlibID string) error { return refused(stdlibID, other) }, false},
		"another package":              {func(_, _ string) error { return refused(other) }, false},
		"another refusal":              {func(mainID, _ string) error { return status.Error(codes.InvalidArgument, "INVALID_ARGUMENT: "+mainID) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, lab)
			cause := tc.cause(f.packages[0], f.packages[1])
			f.bank.Fail["VetPackages"] = []error{cause}
			_, err := f.apply()
			if !errors.Is(err, cause) || status.Code(err) != codes.InvalidArgument || f.bank.Calls["VetPackages"] != 1 {
				t.Fatalf("err = %v after %d calls", err, f.bank.Calls["VetPackages"])
			}
			want := "vetting of assets for settlement on bank: "
			if tc.explained {
				want += "there are two different builds of assets 1.0.0, and a LocalNet can use only one. If you changed its Daml code, raise the version in its daml.yaml, and in the daml.yaml of each package that depends on it.\nCanton's error: "
			}
			if err.Error() != want+cause.Error() {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestExplainSameVersion_IgnoresPackagesItCannotName(t *testing.T) {
	cause := errors.New("KNOWN_PACKAGE_VERSION: abc")
	for name, d := range map[string]DAR{
		"no ID":                    {Packages: []string{""}, labels: map[string]string{"": "assets 1.0.0"}},
		"no version":               {Packages: []string{"abc"}, labels: map[string]string{}},
		"named by another package": {Packages: []string{"def"}, labels: map[string]string{"def": "assets 1.0.0"}},
	} {
		if err := explainSameVersion(cause, []DAR{d}); err != cause {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPrepare(t *testing.T) {
	dir := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "app", "daml.yaml"), "name: app\nversion: 1.0.0\n")
	write(filepath.Join(dir, "all", "multi-package.yaml"), "packages: [./one]\n")
	write(filepath.Join(dir, "all", "one", "daml.yaml"), "name: one\nversion: 2.0.0\n")
	write(filepath.Join(dir, "broken.dar"), "not a DAR")
	project := func(name string) *types.LocalNetConfigPlan {
		return &types.LocalNetConfigPlan{Packages: []types.LocalNetConfigPackagePlan{{Name: name, Source: localnetconfig.PackageSourceDaml, Path: filepath.Join(dir, name)}}}
	}
	var builds []string
	build := func(_ context.Context, project string, all bool) error {
		builds = append(builds, filepath.Base(project))
		if all {
			builds = append(builds, "--all")
			darfiletest.Write(t, filepath.Join(project, "one", ".daml", "dist", "one-2.0.0.dar"))
			return nil
		}
		darfiletest.Write(t, filepath.Join(project, ".daml", "dist", "app-1.0.0.dar"))
		return nil
	}
	for range 2 {
		for _, name := range []string{"app", "all"} {
			dars, err := Prepare(context.Background(), project(name), build)
			if err != nil || len(dars[name]) != 1 || len(dars[name][0].Packages) != 2 {
				t.Errorf("%s: %+v, %v", name, dars, err)
			}
		}
	}
	if !slices.Equal(builds, []string{"app", "all", "--all"}) {
		t.Errorf("builds = %v", builds)
	}

	for name, plan := range map[string]*types.LocalNetConfigPlan{
		"broken.dar": {Packages: []types.LocalNetConfigPackagePlan{{Name: "x", Source: localnetconfig.PackageSourceDAR, Path: filepath.Join(dir, "broken.dar")}}},
		"gone.dar":   {Packages: []types.LocalNetConfigPackagePlan{{Name: "x", Source: localnetconfig.PackageSourceDAR, Path: filepath.Join(dir, "gone.dar")}}},
	} {
		if _, err := Prepare(context.Background(), plan, build); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
