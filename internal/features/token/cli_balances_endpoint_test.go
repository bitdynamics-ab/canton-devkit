package token

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestBuildBalances_EndpointOptional(t *testing.T) {
	cmd := buildBalances(registryDeps())

	ep := cmd.Flags().Lookup("endpoint")
	if ep == nil {
		t.Fatal("balances has no --endpoint flag")
	}
	if _, required := ep.Annotations[cobra.BashCompOneRequiredFlag]; required {
		t.Error("--endpoint must NOT be required — it resolves from --instance")
	}

	inst := cmd.Flags().Lookup("instance")
	if inst == nil {
		t.Fatal("balances has no --instance flag")
	}
	if _, required := inst.Annotations[cobra.BashCompOneRequiredFlag]; !required {
		t.Error("--instance must stay required")
	}
}
