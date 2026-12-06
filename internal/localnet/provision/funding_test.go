package provision

import (
	"context"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func fundedLab() *types.TopologyPlan {
	plan := labPlan()
	plan.Parties[0].Amulets = "1000"
	plan.Parties[1].Amulets = "250.5"
	return plan
}

func rat(s string) *big.Rat {
	r, _ := new(big.Rat).SetString(s)
	return r
}

func TestProvision_FundsTheDeclaredBalance(t *testing.T) {
	c := labClients()
	plan := fundedLab()
	report, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r1", Retry: fastRetry})
	if err != nil {
		t.Fatal(err)
	}
	alpha, beta := c["alpha"], c["beta"]
	if got := alpha.balances["issuer-app"]; got == nil || got.Cmp(rat("1000")) != 0 {
		t.Fatalf("issuer funded through its declared wallet user: %v", got)
	}
	if got := beta.balances["alice"]; got == nil || got.Cmp(rat("250.5")) != 0 {
		t.Fatalf("alice funded through the implicit wallet user: %v", got)
	}
	if beta.onboarded["alice"] != "alice::beta-ns" {
		t.Fatalf("implicit wallet user not onboarded: %v", beta.onboarded)
	}
	if len(alpha.taps) != 1 || !strings.HasPrefix(alpha.taps[0], "issuer-app devkit-fund-lab-") || !strings.HasSuffix(alpha.taps[0], "-r1-1") {
		t.Fatalf("taps %v", alpha.taps)
	}
	acts := actions(report)
	if acts["funding funding alpha/issuer"] != ActionUpdated || acts["funding wallet beta/alice"] != ActionCreated {
		t.Fatalf("actions %v", acts)
	}
	item := report.Phases[3].Items[0]
	if item.Detail != "balance 0 → 1000 (tapped 5.0000000000 USD)" {
		t.Fatalf("detail %q", item.Detail)
	}

	again, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r2", Retry: fastRetry})
	if err != nil {
		t.Fatal(err)
	}
	if acts := actions(again); acts["funding funding alpha/issuer"] != ActionExists || len(alpha.taps) != 1 {
		t.Fatalf("second run tapped again: %v %v", acts, alpha.taps)
	}
}

func TestProvision_TopsUpAfterSpending(t *testing.T) {
	c := labClients()
	plan := fundedLab()
	c["alpha"].balances["issuer-app"] = rat("400")
	if _, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r3", Retry: fastRetry}); err != nil {
		t.Fatal(err)
	}
	if got := c["alpha"].balances["issuer-app"]; got.Cmp(rat("1000")) != 0 {
		t.Fatalf("balance %s", got.FloatString(10))
	}
	if !strings.Contains(c["alpha"].taps[0], "-r3-1") {
		t.Fatalf("taps %v", c["alpha"].taps)
	}
}

func TestProvision_ARetriedRunIsCreditedOnce(t *testing.T) {
	c := labClients()
	plan := fundedLab()
	plan.Parties = plan.Parties[:1]
	if _, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "same", Retry: fastRetry}); err != nil {
		t.Fatal(err)
	}
	c["alpha"].balances["issuer-app@before"] = rat("0")
	c["alpha"].lag = 2
	report, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "same", Retry: fastRetry})
	if err != nil {
		t.Fatal(err)
	}
	if got := c["alpha"].balances["issuer-app"]; len(c["alpha"].taps) != 1 || got.Cmp(rat("1000")) != 0 {
		t.Fatalf("taps %v, balance %s: the retried run must reuse its command id and be credited once", c["alpha"].taps, got.FloatString(10))
	}
	if acts := actions(report); acts["funding funding alpha/issuer"] != ActionUpdated {
		t.Fatalf("actions %v", acts)
	}
}

func TestProvision_WaitsForTheBalanceToCatchUp(t *testing.T) {
	c := labClients()
	plan := fundedLab()
	plan.Parties = plan.Parties[:1]
	c["alpha"].lag = 3
	if _, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r", Retry: fastRetry}); err != nil {
		t.Fatal(err)
	}
	if len(c["alpha"].taps) != 1 {
		t.Fatalf("tapped %d times while the balance lagged", len(c["alpha"].taps))
	}
}

func TestProvision_DoesNotTapAgainBeforeATapShowsInTheBalance(t *testing.T) {
	c := labClients()
	plan := fundedLab()
	plan.Parties = plan.Parties[:1]
	c["alpha"].lag = 1_000_000
	_, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r", Retry: fastRetry})
	if err == nil || !strings.Contains(err.Error(), "the balance of issuer-app still reads 0 after a tap of 5.0000000000 USD") {
		t.Fatalf("err = %v", err)
	}
	if got := c["alpha"].balances["issuer-app"]; len(c["alpha"].taps) != 1 || got.Cmp(rat("1000")) != 0 {
		t.Fatalf("taps %v, balance %s: a tap that has not shown yet must not be followed by another", c["alpha"].taps, got.FloatString(10))
	}

	c["alpha"].lag = 0
	report, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r2", Retry: fastRetry})
	if err != nil {
		t.Fatal(err)
	}
	if acts := actions(report); acts["funding funding alpha/issuer"] != ActionExists || len(c["alpha"].taps) != 1 {
		t.Fatalf("once the tap shows, a new run must find the balance: %v, taps %v", acts, c["alpha"].taps)
	}
}

func TestProvision_TopsUpWhenATapCreditsLessThanAsked(t *testing.T) {
	c := labClients()
	plan := fundedLab()
	plan.Parties = plan.Parties[:1]
	c["alpha"].tapPrices = []string{"0.01"}
	report, err := Provision(context.Background(), plan, c, Options{Instance: "lab", RunID: "r", Retry: fastRetry})
	if err != nil {
		t.Fatal(err)
	}
	if got := c["alpha"].balances["issuer-app"]; len(c["alpha"].taps) != 2 || got.Cmp(rat("1000")) != 0 {
		t.Fatalf("taps %v, balance %s", c["alpha"].taps, got.FloatString(10))
	}
	if d := report.Phases[3].Items[0].Detail; d != "balance 0 → 1000 (tapped 5.0000000000 + 2.5000000000 USD)" {
		t.Fatalf("detail %q", d)
	}
}

func TestProvision_FundingFailsOnAPermanentTapError(t *testing.T) {
	c := labClients()
	c["alpha"].failures["Tap"] = []error{&HTTPError{Status: 400, Body: "bad amount"}}
	_, err := Provision(context.Background(), fundedLab(), c, Options{Instance: "lab", RunID: "r", Retry: fastRetry})
	if err == nil || !strings.Contains(err.Error(), "funding: funding issuer on alpha: tap 5.0000000000 USD for issuer-app") {
		t.Fatalf("err = %v", err)
	}
}

func TestProvision_FundingRetriesUnavailableRounds(t *testing.T) {
	c := labClients()
	c["alpha"].failures["OpenRounds"] = []error{status.Error(codes.Unavailable, "scan")}
	if _, err := Provision(context.Background(), fundedLab(), c, Options{Instance: "lab", RunID: "r", Retry: fastRetry}); err != nil {
		t.Fatal(err)
	}
}

func TestLatestOpenRound(t *testing.T) {
	now := time.Now()
	rounds := []MiningRound{
		{Number: 3, AmuletPrice: "0.1", OpensAt: now.Add(-time.Hour)},
		{Number: 5, AmuletPrice: "0.3", OpensAt: now.Add(time.Minute)},
		{Number: 4, AmuletPrice: "0.2", OpensAt: now.Add(-time.Second)},
	}
	got, err := latestOpenRound(rounds, now)
	if err != nil || got.Number != 4 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := latestOpenRound(rounds[1:2], now); err == nil {
		t.Fatal("no open round must be an error")
	}
}

func TestCeilDecimal(t *testing.T) {
	for in, want := range map[string]string{
		"5":             "5.0000000000",
		"1/3":           "0.3333333334",
		"0.00000000001": "0.0000000001",
		"1252.5":        "1252.5000000000",
	} {
		if got := ceilDecimal(rat(in)); got != want {
			t.Errorf("ceilDecimal(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestParseRounds(t *testing.T) {
	raw := []byte(`{"open_mining_rounds":[{"contract":{"template_id":"x","contract_id":"c","payload":{"dso":"d","round":{"number":"12"},"amuletPrice":"0.0050000000","opensAt":"2026-12-05T10:00:00Z"}},"domain_id":"g"}],"issuing_mining_rounds":[]}`)
	got, err := parseRounds(raw)
	if err != nil || len(got) != 1 || got[0].Number != 12 || got[0].AmuletPrice != "0.0050000000" || got[0].OpensAt.Hour() != 10 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestWalletUser(t *testing.T) {
	plan := fundedLab()
	if u, implicit := WalletUser(plan, "alpha", "issuer"); u != "issuer-app" || implicit {
		t.Fatalf("declared: %s %v", u, implicit)
	}
	if u, implicit := WalletUser(plan, "beta", "alice"); u != "alice" || !implicit {
		t.Fatalf("implicit: %s %v", u, implicit)
	}
}
