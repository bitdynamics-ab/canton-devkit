package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

func TestTelemetryNotice_ShownBeforeEveryCountedCommand(t *testing.T) {
	root := New(io.Discard, io.Discard, "1.0", "").buildRoot()
	paths := [][]string{{"version"}, {"telemetry", "status"}, {"localnet"}}
	collectVisible(find(t, root, "localnet"), []string{"localnet"}, &paths)
	shown := 0
	for _, path := range paths {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_TELEMETRY_DIR", t.TempDir())
			t.Setenv("DPM_TELEMETRY", "")
			t.Setenv("DO_NOT_TRACK", "")
			t.Cleanup(func() { telemetry.Install(nil) })
			cmd := find(t, root, path...)

			recorded := recordingSink{}
			telemetry.Install(recorded)
			telemetry.RecordCommand(cmd, true)
			counted := len(recorded) > 0

			var out bytes.Buffer
			if telemetry.MaybeNotice(&out, cmd, false) || out.Len() > 0 {
				t.Error("notice shown in a non-interactive run")
			}
			if got := telemetry.MaybeNotice(&out, cmd, true); got != counted {
				t.Errorf("notice shown = %v, but the command is counted = %v", got, counted)
			}
			if counted != (out.Len() > 0) {
				t.Errorf("notice text = %q, but the command is counted = %v", out.String(), counted)
			}
			if telemetry.MaybeNotice(io.Discard, cmd, true) {
				t.Error("notice shown twice")
			}
			if counted {
				shown++
			}
		})
	}
	if shown != len(paths)-3 {
		t.Errorf("notice shown for %d commands, want every localnet subcommand (%d)", shown, len(paths)-3)
	}
}
