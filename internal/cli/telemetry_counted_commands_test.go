package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	userText   = "private-user-value"
	userNumber = "48213"
)

type recordingSink map[string]bool

func (s recordingSink) Inc(chart, bucket string) { s[chart+" "+bucket] = true }
func (recordingSink) Persist()                   {}

func TestTelemetry_CountsEveryLocalnetCommandWithoutUserInput(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_TELEMETRY_DIR", t.TempDir())
	t.Cleanup(func() { telemetry.Install(nil) })

	root := New(io.Discard, io.Discard, "1.0", "").buildRoot()
	var paths [][]string
	collectVisible(find(t, root, "localnet"), []string{"localnet"}, &paths)
	if len(paths) == 0 {
		t.Fatal("localnet has no visible subcommands")
	}
	for _, path := range paths {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			recorded := recordingSink{}
			telemetry.Install(recorded)
			telemetry.RecordCommand(runWithUserInput(t, path), true)

			want := []string{"dpm/command " + path[1], "dpm/command_exit " + path[1] + "/ok"}
			if path[1] == "token" && len(path) > 2 {
				want = append(want, "dpm/token_action "+path[2])
			}
			for _, counter := range want {
				if !recorded[counter] {
					t.Errorf("recorded %v, want %q", recorded, counter)
				}
			}
			for counter := range recorded {
				if strings.Contains(counter, userText) || strings.Contains(counter, userNumber) {
					t.Errorf("counter %q contains user input", counter)
				}
			}
		})
	}
}

func TestTelemetry_FilesNeverHoldUserInput(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANTON_DEVKIT_TELEMETRY_DIR", dir)
	t.Setenv("CANTON_DEVKIT_TELEMETRY_ENDPOINT", "")
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("DPM_TELEMETRY", "on")
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("CI", "")
	t.Cleanup(func() { telemetry.Install(nil) })

	for _, args := range [][]string{
		{"localnet", "env", userText},
		{"localnet", "env", "--name", userText},
		{"localnet", "env", "--" + userText},
		{"localnet", userText},
		{"localnet", "token", userText},
		{userText},
		{"telemetry", "_record-install-surface", userText},
	} {
		New(io.Discard, io.Discard, "1.0", "").WithTelemetry().Run(args)
	}

	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var all []byte
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, content...)
	}
	if !bytes.Contains(all, []byte(`"env"`)) {
		t.Fatalf("telemetry files do not count `localnet env`: %s", all)
	}
	if bytes.Contains(all, []byte(userText)) {
		t.Errorf("telemetry files contain user input: %s", all)
	}
}

func runWithUserInput(t *testing.T, path []string) *cobra.Command {
	t.Helper()
	root := New(io.Discard, io.Discard, "1.0", "").buildRoot()
	cmd := find(t, root, path...)
	ran := false
	cmd.Args = cobra.ArbitraryArgs
	cmd.PreRunE, cmd.PreRun, cmd.Run = nil, nil, nil
	cmd.RunE = func(*cobra.Command, []string) error {
		ran = true
		return nil
	}
	args := append([]string{}, path...)
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		switch f.Value.Type() {
		case "string", "stringSlice", "stringArray":
			args = append(args, "--"+f.Name+"="+userText)
		case "int":
			args = append(args, "--"+f.Name+"="+userNumber)
		}
	})
	root.SetArgs(append(args, userText))
	executed, err := root.ExecuteC()
	if !ran && !strings.Contains(err.Error(), "none of the others can be") {
		t.Fatalf("%v did not run: %v", args, err)
	}
	return executed
}

func find(t *testing.T, root *cobra.Command, path ...string) *cobra.Command {
	t.Helper()
	cmd, _, err := root.Find(path)
	if err != nil {
		t.Fatal(err)
	}
	return cmd
}

func collectVisible(parent *cobra.Command, path []string, paths *[][]string) {
	for _, cmd := range parent.Commands() {
		if cmd.Hidden || cmd.Name() == "help" || cmd.Name() == "completion" {
			continue
		}
		child := append(append([]string{}, path...), cmd.Name())
		*paths = append(*paths, child)
		collectVisible(cmd, child, paths)
	}
}
