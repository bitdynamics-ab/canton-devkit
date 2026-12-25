package cli

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// TestDetectMode covers the direct-vs-DPM resolution and marker stripping.
func TestDetectMode(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantMode InvocationMode
		wantArgs []string
	}{
		{"direct localnet", []string{"localnet", "up"}, Direct, []string{"localnet", "up"}},
		{"via dpm", []string{"--via-dpm", "localnet", "up"}, ViaDPM, []string{"localnet", "up"}},
		{"nil args", nil, Direct, nil},
		{"marker only", []string{"--via-dpm"}, ViaDPM, []string{}},
		// Only a leading marker counts; a stray one further down is left
		// alone for the flag parser to reject.
		{"non-leading marker untouched", []string{"localnet", "--via-dpm"}, Direct, []string{"localnet", "--via-dpm"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, args := detectMode(tc.args)
			if mode != tc.wantMode {
				t.Errorf("mode = %v, want %v", mode, tc.wantMode)
			}
			if !reflect.DeepEqual(args, tc.wantArgs) {
				t.Errorf("args = %v, want %v", args, tc.wantArgs)
			}
		})
	}
}

func TestDisplayName(t *testing.T) {
	if got := Direct.displayName(); got != "canton-devkit" {
		t.Errorf("Direct.displayName() = %q, want canton-devkit", got)
	}
	if got := ViaDPM.displayName(); got != "dpm" {
		t.Errorf("ViaDPM.displayName() = %q, want dpm", got)
	}
}

// TestLocalnetHelpUsesDisplayName: the localnet help header must reflect
// how the binary was launched — `canton-devkit localnet …` directly,
// `dpm localnet …` under DPM.
func TestLocalnetHelpUsesDisplayName(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		var out, errb bytes.Buffer
		code := New(&out, &errb, "test", "").Run([]string{"localnet", "--help"})
		if code != 0 {
			t.Fatalf("exit = %d, stderr=%q", code, errb.String())
		}
		if !strings.Contains(out.String(), "canton-devkit localnet") {
			t.Fatalf("direct help should say 'canton-devkit localnet', got %q", out.String())
		}
		if strings.Contains(out.String(), "dpm localnet") {
			t.Fatalf("direct help should not mention 'dpm localnet', got %q", out.String())
		}
	})
	t.Run("via dpm", func(t *testing.T) {
		var out, errb bytes.Buffer
		code := New(&out, &errb, "test", "").Run([]string{"--via-dpm", "localnet", "--help"})
		if code != 0 {
			t.Fatalf("exit = %d, stderr=%q", code, errb.String())
		}
		if !strings.Contains(out.String(), "dpm localnet") {
			t.Fatalf("dpm help should say 'dpm localnet', got %q", out.String())
		}
	})
}

// TestDARProjectFlagVisibilityByMode: `--project` is a normal visible flag
// on `dar build-upload` directly, but hidden under DPM (where the cwd is
// always the Daml project root). It stays functional either way.
func TestDARProjectFlagVisibilityByMode(t *testing.T) {
	t.Run("direct shows --project", func(t *testing.T) {
		var out, errb bytes.Buffer
		code := New(&out, &errb, "test", "").Run([]string{"localnet", "dar", "build-upload", "--help"})
		if code != 0 {
			t.Fatalf("exit = %d, stderr=%q", code, errb.String())
		}
		if !strings.Contains(out.String(), "--project") {
			t.Fatalf("direct build-upload help should list --project, got %q", out.String())
		}
	})
	t.Run("via dpm hides --project", func(t *testing.T) {
		var out, errb bytes.Buffer
		code := New(&out, &errb, "test", "").Run([]string{"--via-dpm", "localnet", "dar", "build-upload", "--help"})
		if code != 0 {
			t.Fatalf("exit = %d, stderr=%q", code, errb.String())
		}
		if strings.Contains(out.String(), "--project") {
			t.Fatalf("dpm build-upload help should hide --project, got %q", out.String())
		}
	})
}

func TestSubcommandHelpUsesDisplayName(t *testing.T) {
	for _, tc := range []struct {
		viaDPM      bool
		want, other string
	}{
		{viaDPM: false, want: "canton-devkit localnet", other: "dpm localnet"},
		{viaDPM: true, want: "dpm localnet", other: "canton-devkit localnet"},
	} {
		localnet, _, err := RootCommand(tc.viaDPM).Find([]string{"localnet"})
		if err != nil {
			t.Fatal(err)
		}
		var check func(*cobra.Command)
		check = func(cmd *cobra.Command) {
			for _, child := range cmd.Commands() {
				usage := child.UsageString()
				if !strings.Contains(usage, tc.want+" ") || strings.Contains(usage, tc.other+" ") {
					t.Errorf("viaDPM=%t %s: usage should say %q:\n%s", tc.viaDPM, child.Name(), tc.want, usage)
				}
				check(child)
			}
		}
		check(localnet)
	}
}

func TestMessagesNameTheCommandTheUserRan(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	for name, args := range map[string][]string{
		"canton-devkit": {"localnet", "status", "ghost"},
		"dpm":           {"--via-dpm", "localnet", "status", "ghost"},
	} {
		var out, errb bytes.Buffer
		if code := New(&out, &errb, "test", "").Run(args); code == 0 {
			t.Fatalf("%s: status of an unknown instance succeeded", name)
		}
		if want := "Run `" + name + " localnet list`"; !strings.Contains(errb.String(), want) {
			t.Errorf("stderr should contain %q, got %q", want, errb.String())
		}
	}
}

func TestFlagPlaceholdersAreNotProse(t *testing.T) {
	var check func(*cobra.Command)
	check = func(cmd *cobra.Command) {
		cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if !strings.Contains(f.Usage, "`") {
				return
			}
			placeholder, _ := pflag.UnquoteUsage(f)
			if placeholder != strings.ToUpper(placeholder) || strings.Contains(placeholder, " ") {
				t.Errorf("%s --%s: pflag shows the first backquoted text as the flag's value, here %q", cmd.CommandPath(), f.Name, placeholder)
			}
		})
		for _, child := range cmd.Commands() {
			check(child)
		}
	}
	check(RootCommand(false))
}
