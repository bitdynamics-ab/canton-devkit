package token

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	localtoken "github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func seedInstanceWithLedgerPort(t *testing.T, name string, port int) {
	t.Helper()
	seedInstanceWithLedgerPorts(t, name, map[string]int{localtoken.DefaultRole: port})
}

func seedInstanceWithLedgerPorts(t *testing.T, name string, ports map[string]int) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DataDir = t.TempDir()
	s.ProjectDir = t.TempDir()
	s.Status = registry.StatusRunning
	s.Ports = map[string]int{}
	for role, port := range ports {
		s.Ports["participant_ledger_"+role] = port
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func TestResolveEndpoint_ExplicitOverrideWins(t *testing.T) {
	var errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&errBuf)
	got, err := resolveEndpoint(cmd, "demo", "app-user", "myhost:6001")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got.Endpoint != "myhost:6001" {
		t.Errorf("explicit --endpoint must win, got %q", got.Endpoint)
	}
	if got.Role != "app-user" {
		t.Errorf("role = %q, want app-user", got.Role)
	}
	if !strings.Contains(errBuf.String(), "using myhost:6001 as app-user") {
		t.Errorf("want resolution announcement on stderr, got %q", errBuf.String())
	}
}

func TestResolveEndpoint_ResolvesFromInstance(t *testing.T) {
	seedInstanceWithLedgerPorts(t, "demo", map[string]int{"app-user": 7501})
	var errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&errBuf)
	got, err := resolveEndpoint(cmd, "demo", "app-user", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got.Endpoint != "localhost:7501" {
		t.Errorf("want localhost:7501, got %q", got.Endpoint)
	}
	if got.Role != "app-user" {
		t.Errorf("role = %q, want app-user", got.Role)
	}
	if !strings.Contains(errBuf.String(), "using localhost:7501 as app-user") {
		t.Errorf("want resolution announcement on stderr, got %q", errBuf.String())
	}
}

func TestResolveEndpoint_MissingPortDiagnostic(t *testing.T) {
	seedTokenInstance(t, "demo")
	var errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&errBuf)
	got, err := resolveEndpoint(cmd, "demo", "app-user", "")
	if err == nil {
		t.Fatal("want an error when no ledger port is captured")
	}
	if got.Endpoint != "" {
		t.Errorf("want empty endpoint on failure, got %q", got.Endpoint)
	}
	msg := errBuf.String()
	if !strings.Contains(msg, "no captured ledger port") {
		t.Errorf("want the missing-port diagnostic on stderr, got: %q", msg)
	}
	if !strings.Contains(msg, "app-user") || !strings.Contains(msg, "demo") {
		t.Errorf("diagnostic must name instance and role, got: %q", msg)
	}
}

func TestTokenLs_OfflineFallbackToRecorded(t *testing.T) {
	seedTokenInstance(t, "demo")
	cmd := buildList()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--instance", "demo"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("token ls: %v", err)
	}
	s := out.String()
	if !strings.Contains(s, "RTK") || !strings.Contains(s, "DECLARED") {
		t.Errorf("want the recorded RTK table with a DECLARED column, got:\n%s", s)
	}
}

func TestTokenLs_OfflineJSONUsesSharedResponse(t *testing.T) {
	seedTokenInstance(t, "demo")
	cmd := buildList()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--instance", "demo", "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("token ls --json: %v\n%s", err, out.String())
	}
	var resp types.TokenListResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode shared response: %v\n%s", err, out.String())
	}
	if resp.Instruments != nil {
		t.Errorf("offline path must not set instruments, got %+v", resp.Instruments)
	}
	if resp.Tokens == nil || len(*resp.Tokens) != 1 || (*resp.Tokens)[0].Symbol != "RTK" {
		t.Errorf("want one recorded RTK token, got %+v", resp.Tokens)
	}
}

func TestTokenLs_EmptyOfflineJSONKeepsTokensArray(t *testing.T) {
	seedInstanceWithLedgerPort(t, "empty", 0)
	cmd := buildList()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--instance", "empty", "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("token ls --json: %v", err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &body); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, out.String())
	}
	if got := string(body["tokens"]); got != "[]" {
		t.Errorf("offline empty list must emit tokens:[], got %q in %s", got, out.String())
	}
	if _, ok := body["instruments"]; ok {
		t.Errorf("offline response must omit instruments: %s", out.String())
	}
}

func TestAllocationWithdraw_ResolvesEndpoint(t *testing.T) {
	seedTokenInstance(t, "demo")
	cmd := buildAllocations()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"withdraw", "--instance", "demo", "--allocation", "abc"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("want an error when no ledger port is captured")
	}
	if !strings.Contains(errBuf.String(), "no captured ledger port") {
		t.Errorf("withdraw must resolve the endpoint and surface the missing-port diagnostic, got: %q", errBuf.String())
	}
}

func TestAllocationAction_PassesResolvedEndpointToRunner(t *testing.T) {
	seedInstanceWithLedgerPorts(t, "demo", map[string]int{localtoken.DefaultRole: 7501})
	var got localtoken.AllocationActionOptions
	cmd := buildAllocationAction("withdraw", "test", func(_ context.Context, _ io.Writer, opts localtoken.AllocationActionOptions) error {
		got = opts
		return nil
	})
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--instance", "demo", "--allocation", "abc"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if got.Endpoint != "localhost:7501" {
		t.Errorf("runner endpoint = %q, want localhost:7501", got.Endpoint)
	}
	if got.Role != localtoken.DefaultRole {
		t.Errorf("runner role = %q, want %q", got.Role, localtoken.DefaultRole)
	}
}

func TestPartyList_AttemptsBestEffortEndpointResolution(t *testing.T) {
	seedInstanceWithLedgerPort(t, "demo", 0)
	prev := resolveLedgerEndpointFn
	called := false
	resolveLedgerEndpointFn = func(instance, role string) string {
		called = instance == "demo" && role == localtoken.DefaultRole
		return ""
	}
	t.Cleanup(func() { resolveLedgerEndpointFn = prev })

	cmd := buildPartyList()
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"--instance", "demo"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("party ls: %v", err)
	}
	if !called {
		t.Error("party ls did not attempt best-effort endpoint resolution")
	}
}

func TestResolveEndpoint_InstanceOnly_EndpointOptional(t *testing.T) {
	seedInstanceWithLedgerPorts(t, "demo", map[string]int{localtoken.DefaultRole: 6001})

	var errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&errBuf)
	got, err := resolveEndpoint(cmd, "demo", "", "")
	if err != nil {
		t.Fatalf("instance-only resolve: %v", err)
	}
	if got.Endpoint != "localhost:6001" {
		t.Errorf("instance-only must resolve the default-role port, got %q", got.Endpoint)
	}
	if got.Role != localtoken.DefaultRole {
		t.Errorf("empty role must normalize to DefaultRole, got %q", got.Role)
	}
	if !strings.Contains(errBuf.String(), "using localhost:6001 as "+localtoken.DefaultRole) {
		t.Errorf("want resolution announcement, got %q", errBuf.String())
	}
}

func TestResolveEndpoint_InstanceAndRole_EndpointOptional(t *testing.T) {
	seedInstanceWithLedgerPorts(t, "demo", map[string]int{
		"app-provider": 6001,
		"app-user":     7001,
	})

	cases := map[string]string{
		"app-provider": "localhost:6001",
		"app-user":     "localhost:7001",
	}
	for role, want := range cases {
		got, err := resolveEndpoint(&cobra.Command{SilenceUsage: true}, "demo", role, "")
		if err != nil {
			t.Fatalf("resolve role %q: %v", role, err)
		}
		if got.Endpoint != want {
			t.Errorf("role %q: got %q, want %q", role, got.Endpoint, want)
		}
		if got.Role != role {
			t.Errorf("role %q: resolved role = %q", role, got.Role)
		}
	}
}

func TestTokenVerb_RunsWithInstanceFlagOnly(t *testing.T) {
	seedInstanceWithLedgerPorts(t, "demo", map[string]int{localtoken.DefaultRole: 6001})

	var got localtoken.AllocationActionOptions
	cmd := buildAllocationAction("withdraw", "test", func(_ context.Context, _ io.Writer, opts localtoken.AllocationActionOptions) error {
		got = opts
		return nil
	})
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--instance", "demo", "--allocation", "abc"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("withdraw with --instance only (no --endpoint): %v", err)
	}
	if got.Endpoint != "localhost:6001" {
		t.Errorf("runner endpoint = %q, want localhost:6001 resolved from --instance", got.Endpoint)
	}
}

func TestTokenVerb_RunsWithInstanceAndRole(t *testing.T) {
	seedInstanceWithLedgerPorts(t, "demo", map[string]int{
		"app-provider": 6001,
		"app-user":     7001,
	})

	var got localtoken.AllocationActionOptions
	cmd := buildAllocationAction("withdraw", "test", func(_ context.Context, _ io.Writer, opts localtoken.AllocationActionOptions) error {
		got = opts
		return nil
	})
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--instance", "demo", "--role", "app-user", "--allocation", "abc"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("withdraw with --instance+--role (no --endpoint): %v", err)
	}
	if got.Endpoint != "localhost:7001" {
		t.Errorf("runner endpoint = %q, want localhost:7001 for --role app-user", got.Endpoint)
	}
	if got.Role != "app-user" {
		t.Errorf("runner role = %q, want app-user", got.Role)
	}
}
