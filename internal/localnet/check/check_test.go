package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
)

func fixed(out Outcome) func(context.Context) Outcome {
	return func(context.Context) Outcome { return out }
}

func sample() []Check {
	return []Check{
		{ID: "host.docker", Suite: "host", Name: "Docker", Run: fixed(Pass("Docker 29 is running"))},
		{ID: "containers.healthy", Suite: "containers", Name: "Containers", Needs: []string{"host.docker"}, Run: fixed(Fail("1 of 3 containers is not healthy").WithDetail("canton: unhealthy").WithRemediation("canton-devkit localnet restart lab"))},
		{ID: "participant.alpha.ledger", Suite: "participant", Name: "Ledger API", Needs: []string{"containers.healthy"}, Run: fixed(Pass("ok"))},
		{ID: "ui.wallet.alpha", Suite: "ui", Name: "Wallet", Run: fixed(Warn("not reachable"))},
	}
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, id string
		want        bool
	}{
		{"host.docker", "host.docker", true},
		{"participant", "participant.alpha.ledger", true},
		{"participant.alpha", "participant.alpha.ledger", true},
		{"participant.al", "participant.alpha.ledger", false},
		{"declared.*", "declared.vetting.assets.alpha.global", true},
		{"declared.vet*", "declared.vetting.assets.alpha.global", true},
		{"declared.*", "host.docker", false},
	} {
		if got := Match(c.pattern, c.id); got != c.want {
			t.Errorf("Match(%q, %q) = %v", c.pattern, c.id, got)
		}
	}
}

func TestRun_SkipsChecksWhoseNeedsFailed(t *testing.T) {
	r, err := Run(context.Background(), types.CheckReport{Target: types.CheckTarget{Kind: "local", Name: "lab"}}, sample(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]types.CheckStatus{}
	for _, res := range r.Results {
		got[res.ID] = res.Status
	}
	if got["participant.alpha.ledger"] != types.CheckSkip || got["containers.healthy"] != types.CheckFail {
		t.Fatalf("statuses %v", got)
	}
	if r.Overall != types.CheckUnhealthy || r.Summary != (types.CheckSummary{Passed: 1, Failed: 1, Warned: 1, Skipped: 1}) {
		t.Fatalf("overall %s, summary %+v", r.Overall, r.Summary)
	}
	if r.SchemaVersion != types.SchemaVersion || r.StartedAt == "" || r.Target.Name != "lab" {
		t.Fatalf("report %+v", r)
	}
}

func TestRun_OnlyAndSkip(t *testing.T) {
	r, err := Run(context.Background(), types.CheckReport{}, sample(), Options{Only: []string{"participant", "ui.*"}, Skip: []string{"ui.wallet.alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Results) != 1 || r.Results[0].ID != "participant.alpha.ledger" || r.Results[0].Status != types.CheckPass {
		t.Fatalf("results %+v: a need that was not selected does not block", r.Results)
	}
	var unknown *UnknownSelectorError
	if _, err := Run(context.Background(), types.CheckReport{}, sample(), Options{Only: []string{"declared.*"}}); !errors.As(err, &unknown) || unknown.Pattern != "declared.*" {
		t.Fatalf("err = %v", err)
	}
}

func TestRun_ACrashOrAHangFailsOnlyThatCheck(t *testing.T) {
	checks := []Check{
		{ID: "a.crash", Run: func(context.Context) Outcome { panic("boom") }},
		{ID: "a.hang", Run: func(ctx context.Context) Outcome { <-ctx.Done(); return Fail("timed out: %v", ctx.Err()) }},
		{ID: "a.empty", Run: func(context.Context) Outcome { return Outcome{Message: "forgot the status"} }},
		{ID: "a.fine", Run: fixed(Pass("ok"))},
	}
	r, err := Run(context.Background(), types.CheckReport{}, checks, Options{CheckTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if r.Results[0].Status != types.CheckFail || !strings.Contains(r.Results[0].Message, "boom") {
		t.Fatalf("crash: %+v", r.Results[0])
	}
	if r.Results[1].Status != types.CheckFail || r.Results[2].Status != types.CheckFail || r.Results[3].Status != types.CheckPass {
		t.Fatalf("results %+v", r.Results)
	}
}

func TestFailed(t *testing.T) {
	warn := types.CheckReport{Summary: types.CheckSummary{Passed: 2, Warned: 1}}
	if Failed(warn, false) || !Failed(warn, true) {
		t.Fatal("warnings fail only with --strict")
	}
	if !Failed(types.CheckReport{Summary: types.CheckSummary{Failed: 1}}, false) {
		t.Fatal("a failure fails")
	}
	if _, overall := Summarize(nil); overall != types.CheckHealthy {
		t.Fatalf("empty overall %s", overall)
	}
}

func TestWrite(t *testing.T) {
	r, _ := Run(context.Background(), types.CheckReport{Target: types.CheckTarget{Kind: "local", Name: "lab"}, SpliceVersion: "0.10.4"}, sample(), Options{})
	var table bytes.Buffer
	if err := Write(&table, FormatTable, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"lab · Splice 0.10.4", "containers.healthy", "canton: unhealthy", "→ canton-devkit localnet restart lab", "1 passed, 1 failed, 1 warned, 1 skipped"} {
		if !strings.Contains(table.String(), want) {
			t.Errorf("table lacks %q:\n%s", want, table.String())
		}
	}
	var js bytes.Buffer
	if err := Write(&js, FormatJSON, r); err != nil {
		t.Fatal(err)
	}
	var back types.CheckReport
	if err := json.Unmarshal(js.Bytes(), &back); err != nil || back.Overall != types.CheckUnhealthy || len(back.Results) != 4 {
		t.Fatalf("json round trip: %v %+v", err, back)
	}
	if err := Write(&js, "junit", r); err == nil {
		t.Fatal("an unknown format must be refused")
	}
}

func TestCollect_AddsProviderChecks(t *testing.T) {
	declared := ProviderFunc(func(context.Context) ([]Check, error) {
		return []Check{{ID: "declared.party.alpha.issuer", Run: fixed(Pass("hosted on global"))}}, nil
	})
	checks, err := Collect(context.Background(), sample(), declared)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Run(context.Background(), types.CheckReport{}, checks, Options{Only: []string{"declared.*"}})
	if err != nil || len(r.Results) != 1 || r.Results[0].ID != "declared.party.alpha.issuer" {
		t.Fatalf("%v %+v", err, r.Results)
	}

	broken := ProviderFunc(func(context.Context) ([]Check, error) { return nil, errors.New("read the saved plan: no such file") })
	if _, err := Collect(context.Background(), sample(), broken); err == nil || !strings.Contains(err.Error(), "saved plan") {
		t.Fatalf("a provider error must stop the run: %v", err)
	}
	twice := ProviderFunc(func(context.Context) ([]Check, error) { return []Check{{ID: "host.docker"}}, nil })
	if _, err := Collect(context.Background(), sample(), twice); err == nil || !strings.Contains(err.Error(), "host.docker") {
		t.Fatalf("a duplicate ID must be refused: %v", err)
	}
}
