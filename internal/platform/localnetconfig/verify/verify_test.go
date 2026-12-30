package verify

import (
	"context"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile/darfiletest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network/networktest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/provision"
)

const lab = `version: 1
name: lab
spliceVersion: 0.11.0
dedicatedSynchronizers: {settlement: {}}
validators:
  - name: bank
    synchronizers: [{name: settlement, priority: 10}]
    parties: [{hint: alice, amulets: "1000"}]
    users: [{id: alice-app, primaryParty: alice, rights: [CanReadAs]}]
packages:
  - {dar: assets.dar, uploadTo: [bank], vet: {global: [bank], settlement: []}}
`

func applied(t *testing.T) (*types.LocalNetConfigPlan, *networktest.Node, networktest.Network, []string) {
	t.Helper()
	dir := t.TempDir()
	mainID, depID := darfiletest.Write(t, filepath.Join(dir, "assets.dar"))
	file, _ := localnetconfig.Parse([]byte(lab))
	plan, _ := localnetconfig.NewPlan(file, localnetconfig.PlanInput{Dirs: []string{dir}})
	bank := networktest.New("bank", "global", "settlement")
	bank.PackagesOf = func([]byte) []string { return []string{mainID, depID} }
	bank.Priority["settlement"] = 10
	net := networktest.Network{"bank": bank, "sv": networktest.New("sv", "global")}
	dars, err := provision.Prepare(context.Background(), plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provision.Apply(context.Background(), plan, dars, net, provision.Options{Retry: networktest.Retry}); err != nil {
		t.Fatal(err)
	}
	return plan, bank, net, []string{mainID, depID}
}

var quick = Options{Retry: networktest.Retry, Limit: time.Minute}

func mustRun(t *testing.T, plan *types.LocalNetConfigPlan, net network.Network, opts Options) types.LocalNetConfigVerifyResponse {
	t.Helper()
	report, err := Run(context.Background(), plan, net, opts)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func problems(report types.LocalNetConfigVerifyResponse) string {
	var found []string
	for _, c := range report.Checks {
		if c.Status != Pass {
			found = append(found, c.Status+" "+Describe(c))
		}
	}
	return strings.Join(found, "\n")
}

func TestRun(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*networktest.Node, []string)
		status string
		want   string
	}{
		"everything in place": {func(*networktest.Node, []string) {}, Pass, ""},
		"no connection":       {func(n *networktest.Node, _ []string) { delete(n.Synchronizers, "settlement") }, Fail, "connection settlement on bank: not connected"},
		"other priority":      {func(n *networktest.Node, _ []string) { n.Priority["settlement"] = 0 }, Fail, "connection settlement on bank: its priority is 0, not 10"},
		"global preferred":    {func(n *networktest.Node, _ []string) { n.Priority["global"] = 20 }, Fail, "connection global on bank: its priority is 20, not 0"},
		"unknown priority":    {func(n *networktest.Node, _ []string) { delete(n.Priority, "settlement") }, Fail, "connection settlement on bank: its priority is unknown"},
		"unreadable priority": {func(n *networktest.Node, _ []string) { n.Fail["Priorities"] = []error{errors.New("boom")} }, Fail, "read its priority: boom"},
		"no party":            {func(n *networktest.Node, _ []string) { clear(n.Parties) }, Fail, "party alice on bank: not found"},
		"party on one of two": {func(n *networktest.Node, _ []string) { n.Parties["alice::bank"] = []string{"global::id"} }, Fail, "party alice on bank: not on settlement"},
		"no user":             {func(n *networktest.Node, _ []string) { clear(n.Users) }, Fail, "user alice-app on bank: not found"},
		"no right":            {func(n *networktest.Node, _ []string) { n.Users["alice-app"].Rights = nil }, Fail, "missing rights: CanActAs alice::bank, CanReadAs alice::bank"},
		"other primary party": {func(n *networktest.Node, _ []string) {
			n.Users["alice-app"].Primary = "other::bank"
			n.Users["alice"] = &networktest.User{Primary: "alice::bank"}
			n.Wallets["alice"] = big.NewRat(1000, 1)
		}, Warn, "an existing user keeps its primary party"},
		"no wallet":               {func(n *networktest.Node, _ []string) { clear(n.Wallets) }, Fail, "has no wallet"},
		"spent":                   {func(n *networktest.Node, _ []string) { n.Wallets["alice-app"] = big.NewRat(5, 1) }, Warn, "holds 5 Amulet, less than the declared 1000"},
		"spent to almost nothing": {func(n *networktest.Node, _ []string) { n.Wallets["alice-app"] = big.NewRat(1, 1_000_000) }, Warn, "holds 0.000001 Amulet, less than the declared 1000"},
		"earned":                  {func(n *networktest.Node, _ []string) { n.Wallets["alice-app"] = big.NewRat(5000, 1) }, Pass, ""},
		"no package":              {func(n *networktest.Node, _ []string) { clear(n.Packages) }, Fail, "assets.dar is not uploaded"},
		"dependency not vetted":   {func(n *networktest.Node, ids []string) { delete(n.Vetted["global::id"], ids[1]) }, Fail, "vetting assets on global on bank: 1 package not vetted"},
		"vetted somewhere else":   {func(n *networktest.Node, ids []string) { n.Vetted["settlement::id"] = map[string]bool{ids[0]: true} }, Warn, "vetted, but the file does not declare it"},
		"only a dependency else":  {func(n *networktest.Node, ids []string) { n.Vetted["settlement::id"] = map[string]bool{ids[1]: true} }, Pass, ""},
		"unreadable balance":      {func(n *networktest.Node, _ []string) { n.Fail["Balance"] = []error{errors.New("boom")} }, Fail, "balance alice on bank: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			plan, bank, net, ids := applied(t)
			tc.change(bank, ids)
			report := mustRun(t, plan, net, quick)
			found := problems(report)
			if report.OK != (tc.status != Fail) || report.Passed+report.Warnings+report.Failed != len(report.Checks) {
				t.Errorf("report = %+v", report)
			}
			if tc.status == Pass {
				if found != "" {
					t.Errorf("found %s", found)
				}
				return
			}
			if !strings.Contains(found, tc.want) || !strings.Contains(found, tc.status+" ") {
				t.Errorf("found %s\nwant %s %s", found, tc.status, tc.want)
			}
		})
	}
}

func TestRun_AnUnreachableValidatorFailsEveryCheck(t *testing.T) {
	plan, _, net, _ := applied(t)
	delete(net, "bank")
	report := mustRun(t, plan, net, quick)
	if report.OK || report.Passed != 1 || report.Failed != len(report.Checks)-1 {
		t.Errorf("report = %+v", report)
	}
}

func planOf(t *testing.T, yaml string, dirs ...string) *types.LocalNetConfigPlan {
	t.Helper()
	file, issues := localnetconfig.Parse([]byte(yaml))
	plan, more := localnetconfig.NewPlan(file, localnetconfig.PlanInput{Dirs: dirs})
	for _, i := range append(issues, more...) {
		if i.Severity == localnetconfig.SeverityError {
			t.Fatalf("%s: %s", i.Path, i.Message)
		}
	}
	return plan
}

const threeUsers = `version: 1
spliceVersion: 0.11.0
validators:
  - name: bank
    parties: [{hint: a, amulets: "1"}, {hint: b, amulets: "1"}, {hint: c, amulets: "1"}]
    users: [{id: ua, primaryParty: a}, {id: ub, primaryParty: b}, {id: ops, rights: [ParticipantAdmin]}]
`

func threeUsersApplied(t *testing.T) (*types.LocalNetConfigPlan, *networktest.Node, networktest.Network) {
	t.Helper()
	plan := planOf(t, threeUsers)
	bank := networktest.New("bank", "global")
	net := networktest.Network{"bank": bank, "sv": networktest.New("sv", "global")}
	if _, err := provision.Apply(context.Background(), plan, nil, net, provision.Options{Retry: networktest.Retry}); err != nil {
		t.Fatal(err)
	}
	clear(bank.Calls)
	return plan, bank, net
}

func TestRun_ReadsEachListOnce(t *testing.T) {
	plan, bank, net := threeUsersApplied(t)
	if report := mustRun(t, plan, net, quick); !report.OK || report.Warnings > 0 {
		t.Errorf("found %s", problems(report))
	}
	if bank.Calls["WalletUsers"] != 1 || bank.Calls["PrimaryParty"] != 4 || bank.Calls["Identity"] != 1 {
		t.Errorf("calls = %v", bank.Calls)
	}

	for range 1000 {
		bank.Fail["WalletUsers"] = append(bank.Fail["WalletUsers"], &network.HTTPError{Status: 503})
	}
	start := time.Now()
	report := mustRun(t, plan, net, quick)
	if spent := time.Since(start); report.Failed != 5 || spent > 2*networktest.Retry.Budget {
		t.Errorf("%d failed in %s, with one list that cannot be read and a budget of %s", report.Failed, spent, networktest.Retry.Budget)
	}
}

func TestRun_AUserThatKeptAPrimaryPartyIsAWarning(t *testing.T) {
	plan, bank, net := threeUsersApplied(t)
	bank.Users["ops"].Primary = "a::bank"
	report := mustRun(t, plan, net, quick)
	if !report.OK || problems(report) != "warn user ops on bank: its primary party is a::bank, not (none); an existing user keeps its primary party" {
		t.Errorf("found %s", problems(report))
	}
}

type hanging struct{ *networktest.Node }

func (hanging) Rights(ctx context.Context, _ string) ([]network.Right, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type nodes map[string]network.Node

func (n nodes) Node(_ context.Context, name string) (network.Node, error) { return n[name], nil }

func TestRun_StopsAtItsLimit(t *testing.T) {
	plan, bank, net := threeUsersApplied(t)
	patient := network.RetryPolicy{Initial: time.Millisecond, Max: time.Millisecond, Budget: time.Hour, Call: time.Hour}
	report := mustRun(t, plan, nodes{"sv": net["sv"], "bank": hanging{bank}}, Options{Retry: patient, Limit: 100 * time.Millisecond})
	if report.OK || report.Passed != 5 || report.Failed != 6 || strings.Count(problems(report), "not checked within 100ms") != 6 {
		t.Errorf("passed %d, found %s", report.Passed, problems(report))
	}
}

func TestRun_StopsWhenInterrupted(t *testing.T) {
	plan, bank, net := threeUsersApplied(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if report, err := Run(ctx, plan, net, quick); !errors.Is(err, context.Canceled) || report.OK || len(bank.Calls) > 0 {
		t.Errorf("err = %v, ok = %v, calls = %v", err, report.OK, bank.Calls)
	}
}

type slowToConnect struct {
	*networktest.Node
	alias string
	asked int
}

type slowPriority struct {
	*networktest.Node
	early map[string]int
}

func (s *slowPriority) Priorities(ctx context.Context) (map[string]int, error) {
	found, err := s.Node.Priorities(ctx)
	if s.Calls["Priorities"] < 3 {
		return s.early, err
	}
	return found, err
}

func TestRun_WaitsForPriorities(t *testing.T) {
	plan := planOf(t, "version: 1\nspliceVersion: 0.11.0\ndedicatedSynchronizers: {settlement: {alias: settle}}\nvalidators: [{name: bank, synchronizers: [{name: settlement, priority: 10}]}]\n")
	for name, early := range map[string]map[string]int{
		"not set yet":       {"global": 0, "settle": 0},
		"reconnecting":      {"global": 0},
		"nothing connected": {},
	} {
		bank := networktest.New("bank", "global", "settle")
		bank.Priority["settle"] = 10
		report := mustRun(t, plan, nodes{"sv": networktest.New("sv", "global"), "bank": &slowPriority{Node: bank, early: early}}, quick)
		if !report.OK || bank.Calls["Priorities"] != 3 {
			t.Errorf("%s: %s after %d reads", name, problems(report), bank.Calls["Priorities"])
		}
		connected := types.LocalNetConfigCheck{Kind: "connection", Validator: "bank", Name: "settle", Status: Pass, Message: "connected with priority 10"}
		if !slices.Contains(report.Checks, connected) {
			t.Errorf("%s: checks = %+v", name, report.Checks)
		}
	}
}

func TestRun_ReadsThePrioritiesOfAValidatorOnce(t *testing.T) {
	plan, bank, net, _ := applied(t)
	clear(bank.Calls)
	if report := mustRun(t, plan, net, quick); !report.OK || bank.Calls["Priorities"] != 1 {
		t.Errorf("%s after %d reads", problems(report), bank.Calls["Priorities"])
	}
	for range 1000 {
		bank.Fail["Priorities"] = append(bank.Fail["Priorities"], &network.HTTPError{Status: 503})
	}
	start := time.Now()
	report := mustRun(t, plan, net, quick)
	if spent := time.Since(start); report.Failed != 2 || spent > 2*networktest.Retry.Budget {
		t.Errorf("%d failed in %s, with a budget of %s", report.Failed, spent, networktest.Retry.Budget)
	}
}

func (s *slowToConnect) Identity(ctx context.Context) (network.Identity, error) {
	id, err := s.Node.Identity(ctx)
	if s.asked++; s.asked < 3 {
		delete(id.Synchronizers, s.alias)
	}
	return id, err
}

func TestRun_WaitsForConnections(t *testing.T) {
	plan := planOf(t, "version: 1\nspliceVersion: 0.11.0\ndedicatedSynchronizers: {settlement: {alias: settle}}\nvalidators: [{name: bank, synchronizers: [{name: settlement}]}]\n")
	net := nodes{
		"sv":   &slowToConnect{Node: networktest.New("sv", "global"), alias: "global"},
		"bank": &slowToConnect{Node: networktest.New("bank", "global", "settle"), alias: "settle"},
	}
	if report := mustRun(t, plan, net, quick); !report.OK || report.Passed != 3 {
		t.Errorf("found %s", problems(report))
	}
	net["bank"] = networktest.New("bank", "global")
	if report := mustRun(t, plan, net, quick); report.Passed != 2 || problems(report) != "fail connection settle on bank: not connected" {
		t.Errorf("found %s", problems(report))
	}
}

func TestRun_UsesTheGivenDARs(t *testing.T) {
	plan, _, net, _ := applied(t)
	dars, err := provision.Prepare(context.Background(), plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(plan.Packages[0].Path); err != nil {
		t.Fatal(err)
	}
	if report := mustRun(t, plan, net, Options{Retry: quick.Retry, Limit: quick.Limit, DARs: dars}); !report.OK {
		t.Errorf("found %s", problems(report))
	}
	if report := mustRun(t, plan, net, quick); report.Failed != 3 || !strings.Contains(problems(report), "assets.dar") {
		t.Errorf("without the DAR: %s", problems(report))
	}
}

func TestRun_APackageThatAnotherOneNeedsIsNotADifference(t *testing.T) {
	plan, bank, net, ids := applied(t)
	bank.Vetted["settlement::id"] = map[string]bool{ids[0]: true, ids[1]: true}
	if report := mustRun(t, plan, net, quick); report.Warnings != 1 {
		t.Fatalf("found %s", problems(report))
	}
	user := plan.Packages[0]
	user.Name = "app"
	plan.Packages = append(plan.Packages, user)
	plan.Vetting = append(plan.Vetting, types.LocalNetConfigVetCell{Package: "app", Node: "bank", Synchronizer: "settlement"})
	if report := mustRun(t, plan, net, quick); !report.OK || report.Warnings != 0 {
		t.Errorf("found %s", problems(report))
	}
}
