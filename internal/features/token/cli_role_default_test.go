package token

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func TestCLIParticipantFlags_LeaveTheDefaultToTheInstance(t *testing.T) {
	roleDefault := func(c *cobra.Command) string {
		if f := c.Flags().Lookup("participant"); f != nil {
			return f.DefValue
		}
		if f := c.InheritedFlags().Lookup("participant"); f != nil {
			return f.DefValue
		}
		return "<no --role flag>"
	}
	allocations := buildAllocations()
	sub := func(parent *cobra.Command, name string) *cobra.Command {
		for _, c := range parent.Commands() {
			if c.Name() == name {
				return c
			}
		}
		t.Fatalf("subcommand %q not found under %q", name, parent.Name())
		return nil
	}
	builders := []struct {
		name string
		flag func() string
	}{
		{"mint", func() string { return roleDefault(buildMint()) }},
		{"burn", func() string { return roleDefault(buildBurn()) }},
		{"transfer", func() string { return roleDefault(buildTransfer()) }},
		{"transfer accept", func() string { return roleDefault(buildTransferAccept()) }},
		{"activity", func() string { return roleDefault(buildActivity()) }},
		{"ls", func() string { return roleDefault(buildList()) }},
		{"allocate", func() string { return roleDefault(buildAllocate()) }},
		{"allocations", func() string { return roleDefault(allocations) }},
		{"allocations withdraw", func() string { return roleDefault(sub(allocations, "withdraw")) }},
		{"allocations cancel", func() string { return roleDefault(sub(allocations, "cancel")) }},
		{"balance", func() string { return roleDefault(buildBalance()) }},
		{"balances", func() string { return roleDefault(buildBalances()) }},
		{"create", func() string { return roleDefault(buildCreate(registryDeps())) }},
		{"demo", func() string { return roleDefault(buildDemo(registryDeps())) }},
		{"faucet", func() string { return roleDefault(buildFaucet()) }},
		{"party new", func() string { return roleDefault(buildPartyNew(registryDeps())) }},
		{"party ls", func() string { return roleDefault(buildPartyList(registryDeps())) }},
		{"summary", func() string { return roleDefault(buildSummary()) }},
		{"transfers", func() string { return roleDefault(buildTransfers()) }},
	}
	for _, tc := range builders {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.flag(); got != "" {
				t.Errorf("--participant default = %q, want none", got)
			}
		})
	}
}

func seedInstanceWithDefaultParticipant(t *testing.T) string {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("gen", "0.10.4")
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Status = registry.StatusRunning
	s.Topology = &registry.Topology{
		DefaultParticipant: "beta",
		Participants: []registry.Participant{
			{Name: "app-provider", Ports: map[string]int{registry.PortLedger: 5101}},
			{Name: "beta", Ports: map[string]int{registry.PortLedger: 5201}},
		},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	return s.Name
}

func TestTokenCommands_FollowTheDefaultParticipantOfTheInstance(t *testing.T) {
	instance := seedInstanceWithDefaultParticipant(t)
	var got AllocationActionOptions
	withdraw := buildAllocationAction("withdraw", "test", func(_ context.Context, _ io.Writer, opts AllocationActionOptions) error {
		got = opts
		return nil
	})
	var errBuf bytes.Buffer
	withdraw.SetErr(&errBuf)
	withdraw.SetArgs([]string{"--instance", instance, "--allocation", "abc"})
	if err := withdraw.Execute(); err != nil {
		t.Fatal(err)
	}
	if got.Role != "beta" || got.Endpoint != "localhost:5201" || !strings.Contains(errBuf.String(), "using localhost:5201 as beta") {
		t.Errorf("withdraw runs as %q on %q, stderr %q", got.Role, got.Endpoint, errBuf.String())
	}

	identity := buildIdentity()
	var out bytes.Buffer
	identity.SetOut(&out)
	identity.SetArgs([]string{"--instance", instance, "--format", "json"})
	if err := identity.Execute(); err != nil {
		t.Fatal(err)
	}
	var current types.TokenIdentityResponse
	if err := json.Unmarshal(out.Bytes(), &current); err != nil || current.CurrentRole != "beta" {
		t.Errorf("identity = %+v, %v", current, err)
	}

	for role, want := range map[string]string{"": "beta", "app-provider": "app-provider"} {
		if got := roleOrDefault(instance, role); got != want {
			t.Errorf("roleOrDefault(%q) = %q, want %q", role, got, want)
		}
	}
	if got := roleOrDefault("not-registered", ""); got != DefaultRole {
		t.Errorf("roleOrDefault of an unregistered instance = %q, want %q", got, DefaultRole)
	}
}

func TestTokenRoutes_FollowTheDefaultParticipantOfTheInstance(t *testing.T) {
	instance := seedInstanceWithDefaultParticipant(t)
	prev := liveLedgerEndpoint
	liveLedgerEndpoint = func(string, string) string { return "" }
	t.Cleanup(func() { liveLedgerEndpoint = prev })
	srv := tokensSrv(t)
	for query, want := range map[string]string{"": "beta", "&participant=app-provider": "app-provider"} {
		resp, err := http.Get(srv.URL + "/api/tokens/identity?instance=" + instance + query)
		if err != nil {
			t.Fatal(err)
		}
		var got types.TokenIdentityResponse
		err = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if err != nil || got.CurrentRole != want {
			t.Errorf("identity%s = %+v, %v; want %s", query, got, err, want)
		}
	}
}

const unknownBank = `unknown participant "bank" on instance "gen" (participants: app-provider, beta)`

func TestTokenCommands_RefuseAnUnknownParticipant(t *testing.T) {
	seedInstanceWithDefaultParticipant(t)
	for _, line := range []string{
		"mint --instrument RTK --to bob --amount 1",
		"mint --instrument RTK --to bob --amount 1 --endpoint localhost:1",
		"burn --instrument RTK --from bob --amount 1 --yes",
		"transfer --instrument RTK --from alice --to bob --amount 1",
		"transfer accept --id cid",
		"activity --instrument RTK",
		"ls",
		"allocate --instrument RTK --from alice --to bob --amount 1",
		"allocations",
		"allocations withdraw --allocation cid",
		"allocations cancel --allocation cid",
		"balance",
		"balances",
		"create --name Retail --symbol RTK --initial-supply 1 --issuer alice::abc --non-interactive",
		"demo",
		"faucet bob 1 --instrument RTK",
		"party new alice",
		"party ls",
		"summary --instrument RTK",
		"transfers",
	} {
		t.Run(line, func(t *testing.T) {
			cmd := Command(registryDeps())
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append(strings.Fields(line), "--instance", "gen", "--participant", "bank"))
			if err := cmd.Execute(); err == nil || err.Error() != unknownBank {
				t.Errorf("error = %v, want %s", err, unknownBank)
			}
		})
	}
	state, err := registry.Read("gen")
	if err != nil || len(state.Tokens) != 0 || len(state.Parties) != 0 {
		t.Errorf("recorded tokens = %v, parties = %v, %v", state.Tokens, state.Parties, err)
	}
}

func TestTokenRoutes_RefuseAnUnknownParticipant(t *testing.T) {
	seedInstanceWithDefaultParticipant(t)
	srv := tokensSrv(t)
	for _, route := range []string{
		"GET /api/tokens",
		"GET /api/tokens/identity",
		"GET /api/tokens/matrix",
		"GET /api/tokens/RTK/summary",
		"GET /api/tokens/RTK/activity",
		"GET /api/tokens/RTK/holdings",
		"GET /api/tokens/transfers",
		"GET /api/tokens/allocations",
		"GET /api/parties",
		"POST /api/tokens",
		"POST /api/tokens/demo",
		"POST /api/tokens/RTK/mint",
		"POST /api/tokens/RTK/transfer",
		"POST /api/tokens/RTK/burn",
		"POST /api/tokens/RTK/faucet",
		"POST /api/tokens/RTK/allocate",
		"POST /api/tokens/transfers/cid/accept",
		"POST /api/tokens/allocations/cid/withdraw",
		"POST /api/tokens/allocations/cid/cancel",
		"POST /api/parties",
	} {
		t.Run(route, func(t *testing.T) {
			method, path, _ := strings.Cut(route, " ")
			body := `{"alias":"alice","participant":"bank"}`
			if route != "POST /api/parties" {
				path, body = path+"?participant=bank&instance=gen", `{}`
			} else {
				path += "?instance=gen"
			}
			req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			got, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(got), "participants: app-provider, beta") {
				t.Errorf("status = %d, body = %s, %v", resp.StatusCode, got, err)
			}
		})
	}
}

func TestMintBurnAccept_MissingPortSurfacesUnresolvedDiagnostic(t *testing.T) {
	verbs := []struct {
		name string
		run  func(out, errBuf *bytes.Buffer) error
	}{
		{
			name: "mint",
			run: func(out, errBuf *bytes.Buffer) error {
				c := buildMint()
				c.SetOut(out)
				c.SetErr(errBuf)
				c.SetArgs([]string{"--instance", "demo", "--instrument", "XYZ", "--to", "bob::xyz", "--amount", "1"})
				return c.Execute()
			},
		},
		{
			name: "burn",
			run: func(out, errBuf *bytes.Buffer) error {
				c := buildBurn()
				c.SetOut(out)
				c.SetErr(errBuf)
				c.SetArgs([]string{"--instance", "demo", "--instrument", "XYZ", "--from", "bob::xyz", "--amount", "1", "--yes"})
				return c.Execute()
			},
		},
		{
			name: "transfer accept",
			run: func(out, errBuf *bytes.Buffer) error {
				c := buildTransferAccept()
				c.SetOut(out)
				c.SetErr(errBuf)
				c.SetArgs([]string{"--instance", "demo", "--id", "cid-1"})
				return c.Execute()
			},
		},
	}
	for _, tc := range verbs {
		t.Run(tc.name, func(t *testing.T) {
			seedTokenInstance(t, "demo")
			var out, errBuf bytes.Buffer
			_ = tc.run(&out, &errBuf)
			msg := errBuf.String()
			if !strings.Contains(msg, "no captured ledger port") {
				t.Errorf("want missing-port diagnostic, got: %q", msg)
			}
			if !strings.Contains(msg, "demo") || !strings.Contains(msg, DefaultRole) {
				t.Errorf("diagnostic must name instance+role, got: %q", msg)
			}
			if strings.Contains(msg, "doesn't implement the V2 standard") {
				t.Errorf("must not mislabel missing port as unsupported instrument: %q", msg)
			}
		})
	}
}
