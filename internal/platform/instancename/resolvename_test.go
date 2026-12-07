package instancename

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func newTestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use: "test [name]",
	}
	cmd.Flags().String("name", "", "Instance name.")
	return cmd
}

func TestResolveName_PositionalOnly(t *testing.T) {
	cmd := newTestCmd()
	got, err := ResolveName(cmd, []string{"mynet"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "mynet" {
		t.Errorf("got %q, want %q", got, "mynet")
	}
}

func TestResolveName_FlagOnly(t *testing.T) {
	cmd := newTestCmd()
	if err := cmd.Flags().Set("name", "mynet"); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveName(cmd, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "mynet" {
		t.Errorf("got %q, want %q", got, "mynet")
	}
}

func TestResolveName_BothErrors(t *testing.T) {
	cmd := newTestCmd()
	if err := cmd.Flags().Set("name", "flagname"); err != nil {
		t.Fatal(err)
	}
	_, err := ResolveName(cmd, []string{"posname"})
	if err == nil {
		t.Fatal("expected error when both positional and --name are provided")
	}
	if !strings.Contains(err.Error(), "not both") {
		t.Errorf("error = %q, want substring %q", err, "not both")
	}
}

func TestResolveName_NeitherErrors(t *testing.T) {
	cmd := newTestCmd()
	_, err := ResolveName(cmd, nil)
	if err == nil {
		t.Fatal("expected error when neither positional nor --name is provided")
	}
	if !strings.Contains(err.Error(), "required") {
		t.Errorf("error = %q, want substring %q", err, "required")
	}
}

func TestResolveName_EmptyPositionalTreatedAsAbsent(t *testing.T) {
	cmd := newTestCmd()
	if _, err := ResolveName(cmd, []string{""}); err == nil || !strings.Contains(err.Error(), "required") {
		t.Errorf("empty positional: err = %v, want the generic name-required message", err)
	}
	if _, err := ResolveName(newTestCmd(), []string{"   "}); err == nil {
		t.Error("whitespace-only positional should be treated as absent")
	}

	cmd2 := newTestCmd()
	if err := cmd2.Flags().Set("name", "dev"); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveName(cmd2, []string{""})
	if err != nil {
		t.Fatalf("empty positional + --name should resolve to the flag, got %v", err)
	}
	if got != "dev" {
		t.Errorf("resolved = %q, want dev", got)
	}
}
