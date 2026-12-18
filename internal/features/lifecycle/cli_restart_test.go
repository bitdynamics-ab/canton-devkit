package lifecycle

import (
	"bytes"
	"strings"
	"testing"
)

func TestRestart_RejectsMalformedService(t *testing.T) {
	cmd := RestartCommand()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"--name", "dev", "--service", "bad name/../etc"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected error for malformed --service")
	}
	if !strings.Contains(errb.String(), "invalid --service") {
		t.Errorf("expected friendly invalid-service message, got stderr=%q", errb.String())
	}
}

func TestRestart_RequiresName(t *testing.T) {
	cmd := RestartCommand()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"--service", "canton"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error when name is omitted")
	}
}

func TestRestart_PositionalName(t *testing.T) {
	cmd := RestartCommand()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"dev"})
	err := cmd.Execute()
	if err != nil && strings.Contains(errb.String(), "required") {
		t.Errorf("positional name was not resolved; stderr=%q", errb.String())
	}
}
