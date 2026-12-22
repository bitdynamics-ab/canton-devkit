package cli

import (
	"io"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
	"github.com/spf13/cobra"
)

type recordingSink map[string]bool

func (s recordingSink) Inc(chart, bucket string) { s[chart+" "+bucket] = true }
func (recordingSink) Persist()                   {}

func TestTelemetry_CountsEveryLocalnetCommand(t *testing.T) {
	recorded := recordingSink{}
	telemetry.Install(recorded)
	t.Cleanup(func() { telemetry.Install(nil) })

	root := New(io.Discard, io.Discard, "1.0", "").buildRoot()
	assertCounted := func(cmd *cobra.Command, list, chart, bucket string) {
		t.Helper()
		telemetry.Inc(chart, bucket)
		if !recorded[chart+" "+bucket] {
			t.Errorf("%s drops %q, so `%s` is never counted: add %q to %s in internal/platform/telemetry/allowlist.go",
				chart, bucket, cmd.CommandPath(), cmd.Name(), list)
		}
	}
	for _, cmd := range visibleSubcommands(t, root, "localnet") {
		assertCounted(cmd, "commandVerbs", "dpm/command", localnetVerb(cmd))
	}
	for _, cmd := range visibleSubcommands(t, root, "localnet", "token") {
		assertCounted(cmd, "tokenActions", "dpm/token_action", tokenAction(cmd))
	}
}

func visibleSubcommands(t *testing.T, root *cobra.Command, path ...string) []*cobra.Command {
	t.Helper()
	parent, _, err := root.Find(path)
	if err != nil {
		t.Fatal(err)
	}
	var visible []*cobra.Command
	for _, cmd := range parent.Commands() {
		if !cmd.Hidden && cmd.Name() != "help" && cmd.Name() != "completion" {
			visible = append(visible, cmd)
		}
	}
	if len(visible) == 0 {
		t.Fatalf("%v has no visible subcommands", path)
	}
	return visible
}
