package token

import (
	"bytes"
	"errors"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
)

func TestDemoCmd_RequiresInstance(t *testing.T) {
	cmd := buildDemo()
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
	cmd := buildDemo()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"--instance", "nope"})
	err := cmd.Execute()
	if !errors.Is(err, token.ErrNeedsV2LocalNet) {
		t.Fatalf("want ErrNeedsV2LocalNet, got %v", err)
	}
}
