package token

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCLIValidatorFlags_LeaveTheDefaultToTheInstance(t *testing.T) {
	roleDefault := func(c *cobra.Command) string {
		if f := c.Flags().Lookup("validator"); f != nil {
			return f.DefValue
		}
		if f := c.InheritedFlags().Lookup("validator"); f != nil {
			return f.DefValue
		}
		return "<no --validator flag>"
	}
	allocations := buildAllocations(registryDeps())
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
		{"mint", func() string { return roleDefault(buildMint(registryDeps())) }},
		{"burn", func() string { return roleDefault(buildBurn(registryDeps())) }},
		{"transfer", func() string { return roleDefault(buildTransfer(registryDeps())) }},
		{"transfer accept", func() string { return roleDefault(buildTransferAccept(registryDeps())) }},
		{"activity", func() string { return roleDefault(buildActivity(registryDeps())) }},
		{"ls", func() string { return roleDefault(buildList(registryDeps())) }},
		{"allocate", func() string { return roleDefault(buildAllocate(registryDeps())) }},
		{"allocations", func() string { return roleDefault(allocations) }},
		{"allocations withdraw", func() string { return roleDefault(sub(allocations, "withdraw")) }},
		{"allocations cancel", func() string { return roleDefault(sub(allocations, "cancel")) }},
		{"balance", func() string { return roleDefault(buildBalance(registryDeps())) }},
		{"balances", func() string { return roleDefault(buildBalances(registryDeps())) }},
		{"create", func() string { return roleDefault(buildCreate(registryDeps())) }},
		{"demo", func() string { return roleDefault(buildDemo(registryDeps())) }},
		{"faucet", func() string { return roleDefault(buildFaucet(registryDeps())) }},
		{"party new", func() string { return roleDefault(buildPartyNew(registryDeps())) }},
		{"party ls", func() string { return roleDefault(buildPartyList(registryDeps())) }},
		{"summary", func() string { return roleDefault(buildSummary(registryDeps())) }},
		{"transfers", func() string { return roleDefault(buildTransfers(registryDeps())) }},
	}
	for _, tc := range builders {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.flag(); got != "" {
				t.Errorf("--validator default = %q, want none", got)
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
				c := buildMint(registryDeps())
				c.SetOut(out)
				c.SetErr(errBuf)
				c.SetArgs([]string{"--instance", "demo", "--instrument", "XYZ", "--to", "bob::xyz", "--amount", "1"})
				return c.Execute()
			},
		},
		{
			name: "burn",
			run: func(out, errBuf *bytes.Buffer) error {
				c := buildBurn(registryDeps())
				c.SetOut(out)
				c.SetErr(errBuf)
				c.SetArgs([]string{"--instance", "demo", "--instrument", "XYZ", "--from", "bob::xyz", "--amount", "1", "--yes"})
				return c.Execute()
			},
		},
		{
			name: "transfer accept",
			run: func(out, errBuf *bytes.Buffer) error {
				c := buildTransferAccept(registryDeps())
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
