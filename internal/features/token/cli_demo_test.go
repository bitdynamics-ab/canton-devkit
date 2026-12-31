package token

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestDemoCmdRejectsUnconfirmedRuntime(t *testing.T) {
	seedInstanceWithLedgerPort(t, "demo", 42002)
	probeErr := errors.New("docker unavailable")
	for _, tc := range []struct {
		name      string
		err, want error
	}{
		{"unknown status", nil, ErrNeedsV2LocalNet},
		{"probe failed", probeErr, probeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps := registryDeps()
			deps.LiveState = func(_ context.Context, name string) (*registry.State, error) {
				if tc.err != nil {
					return nil, tc.err
				}
				s := registry.NewState(name, "0.11.0")
				s.Status = "unknown"
				s.Ports["participant_ledger_"+DefaultRole] = 42002
				return s, nil
			}
			cmd := buildDemo(deps)
			cmd.SetArgs([]string{"--instance", "demo"})
			if err := cmd.Execute(); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDemoCmd_RequiresInstance(t *testing.T) {
	cmd := buildDemo(registryDeps())
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err == nil {
		t.Fatal("want error when --instance is missing")
	}
}

func TestDemoCmd_NeedsV2WithoutEndpoint(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	cmd := buildDemo(registryDeps())
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"--instance", "nope"})
	err := cmd.Execute()
	if !errors.Is(err, ErrNeedsV2LocalNet) {
		t.Fatalf("want ErrNeedsV2LocalNet, got %v", err)
	}
}
