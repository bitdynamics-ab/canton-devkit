package localnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func exitOf(err error) int {
	var exit localnet.ExitCodeError
	if errors.As(err, &exit) {
		return int(exit)
	}
	if err != nil {
		return -1
	}
	return 0
}

func TestTopologyVerify_PassesFlagsThrough(t *testing.T) {
	var got localnet.TopologyVerifyOptions
	prev := runTopologyVerifyFn
	t.Cleanup(func() { runTopologyVerifyFn = prev })
	runTopologyVerifyFn = func(_ context.Context, _, _ io.Writer, o localnet.TopologyVerifyOptions) int {
		got = o
		return localnet.ExitCheckFailed
	}
	cmd := buildTopologyVerify()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"lab", "--format", "json", "--strict-balances", "--strict-vetting"})
	if code := exitOf(cmd.Execute()); code != localnet.ExitCheckFailed {
		t.Fatalf("exit %d, want 5", code)
	}
	if got != (localnet.TopologyVerifyOptions{Name: "lab", Format: "json", StrictBalances: true, StrictVetting: true}) {
		t.Fatalf("options %+v", got)
	}

	for args, want := range map[string]string{
		"lab --format junit": "--format must be one of table,json",
		"lab --name other":   "not both",
		"Bad_Name":           "",
	} {
		cmd := buildTopologyVerify()
		var errw bytes.Buffer
		cmd.SetOut(io.Discard)
		cmd.SetErr(&errw)
		cmd.SetArgs(strings.Fields(args))
		if code := exitOf(cmd.Execute()); code != localnet.ExitUserError || !strings.Contains(errw.String(), want) {
			t.Errorf("%s: exit %d, stderr %q", args, code, errw.String())
		}
	}
}

func statusFixture() types.TopologyStatusResponse {
	return types.TopologyStatusResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      "lab",
		Status:        "running",
		Source:        "/lab/localnet.yaml",
		Plan: &types.TopologyPlan{
			SpliceVersion: "0.10.4",
			Nodes:         []types.TopologyNode{{Name: "alpha", Kind: "validator", Origin: "generated", Slot: 1, Synchronizers: []types.TopologyConnection{{Synchronizer: "global"}}}},
			Synchronizers: []types.TopologySynchronizer{{Name: "global", Alias: "global", Origin: "upstream", Members: []string{"alpha"}}},
			Parties:       []types.TopologyPartyPlan{{Node: "alpha", Hint: "issuer", Amulets: "100", Synchronizers: []string{"global"}}},
		},
	}
}

func runStatus(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	cmd := buildTopologyStatus()
	var out, errw bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errw)
	cmd.SetArgs(args)
	return exitOf(cmd.Execute()), out.String(), errw.String()
}

func TestTopologyStatus_PrintsThePlanAndTheLastVerify(t *testing.T) {
	st := statusFixture()
	var asked string
	prev := topologyStatusFn
	t.Cleanup(func() { topologyStatusFn = prev })
	topologyStatusFn = func(name string) (types.TopologyStatusResponse, error) {
		asked = name
		return st, nil
	}

	code, out, _ := runStatus(t, "--name", "lab")
	if code != 0 || asked != "lab" {
		t.Fatalf("exit %d, asked %q", code, asked)
	}
	for _, want := range []string{"lab · Splice 0.10.4 · running", "Topology: /lab/localnet.yaml", "issuer", "Not verified yet: canton-devkit localnet topology verify lab"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	st.LastVerify = &types.CheckReport{
		StartedAt: "2026-12-06T10:00:00Z",
		Overall:   types.CheckUnhealthy,
		Summary:   types.CheckSummary{Passed: 8, Failed: 1, Warned: 1},
		Results: []types.CheckResult{
			{ID: "declared.validator.alpha", Status: types.CheckPass, Message: "ready"},
			{ID: "declared.vetting.token.alpha.global", Status: types.CheckFail, Message: "1 of 2 packages are not vetted on global"},
			{ID: "declared.balance.alpha.issuer", Status: types.CheckWarn, Message: "holds 40, declared at least 100"},
		},
	}
	_, out, _ = runStatus(t, "lab")
	want := "Last verify 2026-12-06T10:00:00Z: unhealthy · 8 passed, 1 failed, 1 warned, 0 skipped\n" +
		"  fail declared.vetting.token.alpha.global  1 of 2 packages are not vetted on global\n" +
		"  warn declared.balance.alpha.issuer  holds 40, declared at least 100\n"
	if !strings.HasSuffix(out, want) || strings.Contains(out, "declared.validator.alpha") {
		t.Errorf("last verify:\n%s", out)
	}

	_, out, _ = runStatus(t, "lab", "--format", "json")
	var decoded types.TopologyStatusResponse
	if err := json.Unmarshal([]byte(out), &decoded); err != nil || decoded.LastVerify == nil || decoded.Plan.SpliceVersion != "0.10.4" {
		t.Fatalf("json %v: %s", err, out)
	}
}

func TestTopologyStatus_Errors(t *testing.T) {
	prev := topologyStatusFn
	t.Cleanup(func() { topologyStatusFn = prev })
	topologyStatusFn = func(name string) (types.TopologyStatusResponse, error) {
		switch name {
		case "gone":
			return types.TopologyStatusResponse{}, registry.ErrNotFound
		case "plain":
			return types.TopologyStatusResponse{}, fmt.Errorf("plain: %w", localnet.ErrNoTopology)
		}
		return types.TopologyStatusResponse{}, errors.New("disk full")
	}
	for args, want := range map[string]int{
		"gone":                 localnet.ExitUserError,
		"plain":                localnet.ExitUserError,
		"broken":               localnet.ExitRuntimeFailure,
		"lab --format yaml":    localnet.ExitUserError,
		"lab --name lab":       localnet.ExitUserError,
		"Bad_Name --format js": localnet.ExitUserError,
	} {
		if code, _, _ := runStatus(t, strings.Fields(args)...); code != want {
			t.Errorf("%s: exit %d, want %d", args, code, want)
		}
	}
}
