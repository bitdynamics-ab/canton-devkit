package ledger

import "testing"

func TestExplorerCLIParticipantFlags_LeaveTheDefaultToTheInstance(t *testing.T) {
	builders := []struct {
		name string
		flag func() string
	}{
		{"contracts ls", func() string { return buildContractsLs().Flags().Lookup("participant").DefValue }},
		{"contracts watch", func() string { return buildContractsWatch().Flags().Lookup("participant").DefValue }},
		{"tx ls", func() string { return buildTxLs().Flags().Lookup("participant").DefValue }},
		{"tx replay", func() string { return buildTxReplay().Flags().Lookup("participant").DefValue }},
	}
	for _, tc := range builders {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.flag(); got != "" {
				t.Errorf("--participant default = %q, want none", got)
			}
		})
	}
}
