package verify

import (
	"context"
	"errors"
	"math/big"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile/darfiletest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network/networktest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/provision"
)

const lab = `version: 1
name: lab
spliceVersion: 0.11.0
dedicatedSynchronizers: {settlement: {}}
validators:
  - name: bank
    synchronizers: [{name: settlement}]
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

func TestRun(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*networktest.Node, []string)
		status string
		want   string
	}{
		"everything in place": {func(*networktest.Node, []string) {}, Pass, ""},
		"no connection":       {func(n *networktest.Node, _ []string) { delete(n.Synchronizers, "settlement") }, Fail, "connection settlement on bank: not connected"},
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
		"dependency not vetted":   {func(n *networktest.Node, ids []string) { delete(n.Vetted["global::id"], ids[1]) }, Fail, "vetting assets on global on bank: 1 packages are not vetted"},
		"vetted somewhere else":   {func(n *networktest.Node, ids []string) { n.Vetted["settlement::id"] = map[string]bool{ids[0]: true} }, Warn, "vetted, but the file does not declare it"},
		"only a dependency else":  {func(n *networktest.Node, ids []string) { n.Vetted["settlement::id"] = map[string]bool{ids[1]: true} }, Pass, ""},
		"unreadable balance":      {func(n *networktest.Node, _ []string) { n.Fail["Balance"] = []error{errors.New("boom")} }, Fail, "balance alice on bank: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			plan, bank, net, ids := applied(t)
			tc.change(bank, ids)
			report := Run(context.Background(), plan, net, networktest.Retry)
			var found []string
			for _, c := range report.Checks {
				if c.Status != Pass {
					found = append(found, c.Status+" "+Describe(c))
				}
			}
			if report.OK != (tc.status != Fail) || report.Passed+report.Warnings+report.Failed != len(report.Checks) {
				t.Errorf("report = %+v", report)
			}
			if tc.status == Pass {
				if len(found) > 0 {
					t.Errorf("found %v", found)
				}
				return
			}
			if all := strings.Join(found, "\n"); !strings.Contains(all, tc.want) || !strings.Contains(all, tc.status+" ") {
				t.Errorf("found %s\nwant %s %s", all, tc.status, tc.want)
			}
		})
	}
}

func TestRun_AnUnreachableValidatorFailsEveryCheck(t *testing.T) {
	plan, _, net, _ := applied(t)
	delete(net, "bank")
	report := Run(context.Background(), plan, net, networktest.Retry)
	if report.OK || report.Passed != 1 || report.Failed != len(report.Checks)-1 {
		t.Errorf("report = %+v", report)
	}
}
