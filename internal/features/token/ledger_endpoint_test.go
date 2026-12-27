package token

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestLedgerEndpointRequiresRunningInstance(t *testing.T) {
	tests := []struct {
		name   string
		status registry.Status
		want   string
	}{
		{name: "running", status: registry.StatusRunning, want: "localhost:42002"},
		{name: "stopped", status: registry.StatusStopped},
		{name: "paused", status: registry.StatusPaused},
		{name: "failed", status: registry.StatusFailed},
		{name: "creating", status: registry.StatusCreating},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := registry.NewState("demo", "0.6.12")
			s.Status = tt.status
			s.Ports["participant_ledger_"+DefaultRole] = 42002
			if got := ledgerEndpoint(s, ""); got != tt.want {
				t.Fatalf("ledgerEndpoint() = %q, want %q", got, tt.want)
			}
		})
	}
}
