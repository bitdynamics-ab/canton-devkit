package provision

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func provisionLab(t *testing.T, plan *types.LocalNetConfigPlan, c fakeClients) (*Report, error) {
	t.Helper()
	return Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r1", Retry: fastRetry})
}

func actions(r *Report) map[string]Action {
	out := map[string]Action{}
	for _, ph := range r.Phases {
		for _, it := range ph.Items {
			out[string(ph.Name)+" "+it.Kind+" "+it.Node+"/"+it.Subject] = it.Action
		}
	}
	return out
}

func TestProvision_CreatesThenFindsEverything(t *testing.T) {
	c := labClients()
	plan := labPlan()
	report, err := provisionLab(t, plan, c)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	want := map[string]Action{
		"parties party alpha/issuer":      ActionCreated,
		"parties party beta/alice":        ActionCreated,
		"users party alpha/treasury":      ActionCreated,
		"users user alpha/issuer-app":     ActionCreated,
		"users user beta/ops":             ActionCreated,
		"wallets wallet alpha/issuer-app": ActionCreated,
	}
	if got := actions(report); !mapsEqual(got, want) {
		t.Fatalf("first run actions:\n got %v\nwant %v", got, want)
	}
	alpha, beta := c["alpha"], c["beta"]
	if got := alpha.hosted["issuer::alpha-ns"]; !slices.Equal(got, []string{"global::sync", "settle::sync"}) {
		t.Fatalf("issuer hosted on %v; want global then settle", got)
	}
	if got := beta.hosted["alice::beta-ns"]; !slices.Equal(got, []string{"global::sync"}) {
		t.Fatalf("alice hosted on %v", got)
	}
	if got := alpha.users["issuer-app"].GetPrimaryParty(); got != "issuer::alpha-ns" {
		t.Fatalf("issuer-app primary party = %q", got)
	}
	if n := len(alpha.rights["issuer-app"]); n != 3 {
		t.Fatalf("issuer-app holds %d rights, want CanActAs+CanReadAs on issuer and CanReadAs on treasury: %v", n, alpha.rights["issuer-app"])
	}
	if !beta.anyParty["ops"] || len(beta.rights["ops"]) != 1 {
		t.Fatalf("ops: any-party %v, rights %v", beta.anyParty["ops"], beta.rights["ops"])
	}
	if got := alpha.onboarded["issuer-app"]; got != "issuer::alpha-ns" {
		t.Fatalf("issuer-app onboarded with %q", got)
	}
	if _, ok := beta.onboarded["ops"]; ok {
		t.Fatal("a user without a primary party must not get a wallet")
	}
	if report.FinishedAt == "" || report.Error != "" || report.Summary() != "6 created" {
		t.Fatalf("report: finished %q, error %q, summary %q", report.FinishedAt, report.Error, report.Summary())
	}

	again, err := provisionLab(t, plan, c)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	for k, a := range actions(again) {
		if a != ActionExists {
			t.Errorf("second run %s = %s, want exists", k, a)
		}
	}
	if alpha.calls["AllocateParty"] != 4 || alpha.calls["CreateUser"] != 1 || alpha.calls["Onboard"] != 1 {
		t.Fatalf("second run must not write: %v", alpha.calls)
	}
	if again.Summary() != "6 already in place" {
		t.Fatalf("summary %q", again.Summary())
	}
}

func TestProvision_AddsAnExistingPartyToANewSynchronizer(t *testing.T) {
	c := labClients()
	c["alpha"].hosted["issuer::alpha-ns"] = []string{"global::sync"}
	plan := labPlan()
	plan.Users = nil
	report, err := provisionLab(t, plan, c)
	if err != nil {
		t.Fatal(err)
	}
	if got := actions(report)["parties party alpha/issuer"]; got != ActionUpdated {
		t.Fatalf("issuer = %s, want updated", got)
	}
	if detail := report.Phases[0].Items[0].Detail; detail != "added on settle" {
		t.Fatalf("detail %q", detail)
	}
}

func TestProvision_AddsAPartyToGlobalWhenOnlyAnotherSynchronizerHostsIt(t *testing.T) {
	c := labClients()
	c["alpha"].hosted["issuer::alpha-ns"] = []string{"settle::sync"}
	c["beta"].hosted["alice::beta-ns"] = []string{"undeclared::sync"}
	plan := labPlan()
	plan.Users = nil
	report, err := provisionLab(t, plan, c)
	if err != nil {
		t.Fatal(err)
	}
	for i, party := range []struct{ node, id string }{{"alpha", "issuer::alpha-ns"}, {"beta", "alice::beta-ns"}} {
		if got := c[party.node].hosted[party.id]; !slices.Contains(got, "global::sync") || len(got) != 2 {
			t.Errorf("%s is hosted on %v, want global added", party.id, got)
		}
		if it := report.Phases[0].Items[i]; it.Action != ActionUpdated || it.Detail != "added on global" {
			t.Errorf("item %+v", it)
		}
	}
}

func TestProvision_KeepsAnExistingPrimaryParty(t *testing.T) {
	c := labClients()
	c["alpha"].users["issuer-app"] = &adminv2.User{Id: "issuer-app", PrimaryParty: "someone::else"}
	report, err := provisionLab(t, labPlan(), c)
	if err != nil {
		t.Fatal(err)
	}
	var item Item
	for _, it := range report.Phases[1].Items {
		if it.Subject == "issuer-app" {
			item = it
		}
	}
	if item.Action != ActionUpdated || !strings.Contains(item.Detail, "keeps primary party someone::else") {
		t.Fatalf("issuer-app item = %+v", item)
	}
	if c["alpha"].users["issuer-app"].GetPrimaryParty() != "someone::else" {
		t.Fatal("the existing primary party was changed")
	}
}

func TestProvision_WaitsForDeclaredSynchronizers(t *testing.T) {
	c := labClients()
	c["alpha"].connectAt = 2
	if _, err := provisionLab(t, labPlan(), c); err != nil {
		t.Fatal(err)
	}
	if got := c["alpha"].calls["ConnectedSynchronizersAll"]; got != 3 {
		t.Fatalf("polled the synchronizers %d times, want 3", got)
	}
}

func TestProvision_RetriesTransientErrors(t *testing.T) {
	c := labClients()
	c["alpha"].failures["AllocateParty"] = []error{status.Error(codes.Unavailable, "down"), status.Error(codes.DeadlineExceeded, "slow")}
	c["alpha"].failures["Onboard"] = []error{&HTTPError{Status: 503}}
	if _, err := provisionLab(t, labPlan(), c); err != nil {
		t.Fatal(err)
	}
	if c["alpha"].calls["Onboard"] != 2 {
		t.Fatalf("onboard calls %d", c["alpha"].calls["Onboard"])
	}
}

func TestProvision_StopsOnAPermanentError(t *testing.T) {
	c := labClients()
	c["beta"].failures["CreateUser"] = []error{status.Error(codes.InvalidArgument, "bad user")}
	report, err := provisionLab(t, labPlan(), c)
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "users: user ops on beta: create") {
		t.Fatalf("err = %v", err)
	}
	if c["beta"].calls["CreateUser"] != 1 {
		t.Fatal("a permanent error must not be retried")
	}
	if got := actions(report)["users user beta/ops"]; got != ActionFailed || report.FinishedAt != "" || report.Error == "" {
		t.Fatalf("report: ops %s, finished %q, error %q", got, report.FinishedAt, report.Error)
	}
	if len(report.Phases) != 2 {
		t.Fatalf("phases after the failure: %d", len(report.Phases))
	}
}

func TestProvision_GivesUpWhenASynchronizerNeverConnects(t *testing.T) {
	c := labClients()
	delete(c["alpha"].syncs, "settle")
	_, err := provisionLab(t, labPlan(), c)
	var p *pendingError
	if !errors.As(err, &p) || !strings.Contains(err.Error(), "alpha is not connected to settle yet") {
		t.Fatalf("err = %v", err)
	}
}

func TestProvision_ReportsProgress(t *testing.T) {
	var lines []string
	var pcts []int
	_, err := Provision(context.Background(), labPlan(), labClients(), Options{Retry: fastRetry, Update: func(d string, pct int) {
		lines = append(lines, d)
		pcts = append(pcts, pct)
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"parties: alpha/issuer", "parties: beta/alice", "users: alpha/issuer-app", "users: beta/ops", "wallets: alpha/issuer-app"}
	if !slices.Equal(lines, want) || !slices.IsSorted(pcts) || pcts[0] != 0 {
		t.Fatalf("progress %v %v", lines, pcts)
	}
}

func TestUserRights(t *testing.T) {
	ids := map[string]string{"treasury": "treasury::ns"}
	u := types.LocalNetConfigUserPlan{
		Rights:  []string{"CanActAs", "CanExecuteAs", "CanReadAsAnyParty", "CanExecuteAsAnyParty", "IdentityProviderAdmin", "CanActAsAnyParty"},
		Parties: []types.LocalNetConfigUserPartyPlan{{Hint: "treasury", Rights: []string{"CanActAs", "CanReadAs"}}},
	}
	rights, anyParty, err := userRights(u, "p::ns", ids)
	if err != nil || !anyParty {
		t.Fatalf("err %v, any-party %v", err, anyParty)
	}
	var got []string
	for _, r := range rights {
		got = append(got, r.String())
	}
	if len(rights) != 7 {
		t.Fatalf("got %d rights: %v", len(rights), got)
	}
	if _, _, err := userRights(types.LocalNetConfigUserPlan{Rights: []string{"CanReadAs"}}, "", nil); err == nil || !strings.Contains(err.Error(), "needs a primaryParty") {
		t.Fatalf("party right without a primary party: %v", err)
	}
	if rights, _, err := userRights(types.LocalNetConfigUserPlan{Rights: []string{"ParticipantAdmin"}}, "", nil); err != nil || len(rights) != 1 {
		t.Fatalf("participant right without a primary party: %v %v", rights, err)
	}
}

func mapsEqual[K comparable, V comparable](a, b map[K]V) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestProvision_RunsOnlyTheRequestedPhase(t *testing.T) {
	phases := func(r *Report) []Phase {
		var out []Phase
		for _, ph := range r.Phases {
			out = append(out, ph.Name)
		}
		return out
	}
	c := labClients()
	report, err := Provision(context.Background(), labPlan(), c, Options{Instance: "lab", RunID: "r1", Retry: fastRetry, Only: PhaseUsers})
	if err != nil || !slices.Equal(phases(report), []Phase{PhaseUsers}) {
		t.Fatalf("users only: %v, %v", phases(report), err)
	}
	if c["alpha"].users["issuer-app"] == nil || c["alpha"].onboarded["issuer-app"] != "" {
		t.Fatalf("users phase: users %v onboarded %v", c["alpha"].users, c["alpha"].onboarded)
	}

	report, err = Provision(context.Background(), labPlan(), labClients(), Options{Instance: "lab", RunID: "r2", Retry: fastRetry, Only: PhaseVetting})
	if err != nil || !slices.Equal(phases(report), []Phase{PhasePackages, PhaseVetting}) {
		t.Fatalf("vetting needs the packages phase first: %v, %v", phases(report), err)
	}

	if _, err := Provision(context.Background(), labPlan(), labClients(), Options{Only: "minting"}); err == nil || !strings.Contains(err.Error(), "parties, users, wallets, funding, packages, vetting") {
		t.Fatalf("unknown phase err = %v", err)
	}
}
