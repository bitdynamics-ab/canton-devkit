package ledger

import "testing"

func TestExplorerCLIRoleFlags_DefaultAppProvider(t *testing.T) {
	builders := []struct {
		name string
		flag func() string
	}{
		{"contracts ls", func() string { return buildContractsLs().Flags().Lookup("validator").DefValue }},
		{"contracts watch", func() string { return buildContractsWatch().Flags().Lookup("validator").DefValue }},
		{"tx ls", func() string { return buildTxLs().Flags().Lookup("validator").DefValue }},
		{"tx replay", func() string { return buildTxReplay().Flags().Lookup("validator").DefValue }},
	}
	for _, tc := range builders {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.flag(); got != "app-provider" {
				t.Errorf("--validator default = %q, want app-provider", got)
			}
		})
	}
}
