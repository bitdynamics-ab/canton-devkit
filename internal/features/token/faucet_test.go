package token

import (
	"context"
	"errors"
	"testing"
)

func TestRunFaucet_RequiresFields(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	err := RunFaucet(context.Background(), nil, FaucetOptions{
		Instance: "demo", Instrument: "RTK", To: "bob",
	})
	if err == nil {
		t.Fatal("want a validation error for missing amount")
	}
}

func TestRunFaucet_DefaultsSourceAndThreadsToTransfer(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	err := RunFaucet(context.Background(), nil, FaucetOptions{
		Instance: "demo", Instrument: "RTK", To: "bob", Amount: "5", Role: "app-user",
	})
	if !errors.Is(err, ErrNeedsV2LocalNet) {
		t.Fatalf("want ErrNeedsV2LocalNet (source defaulted, threaded to transfer), got %v", err)
	}
}
