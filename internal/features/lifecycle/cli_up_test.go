package lifecycle

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
)

func TestUpProfileFlagHelp(t *testing.T) {
	cmd := UpCommand(Feature().Profiles)
	flag := cmd.Flag("profile")
	if flag == nil {
		t.Fatal("expected --profile flag on `up`")
	}
	usage := flag.Usage
	for _, expected := range []string{"prometheus", "grafana", "observability"} {
		if !strings.Contains(usage, expected) {
			t.Errorf("--profile help missing %q reference; users won't find the flag.\nGot: %s", expected, usage)
		}
	}
}

func TestUpHelpTellsWhichVersionAConfigRuns(t *testing.T) {
	version, ok := localnetconfig.DefaultSpliceVersion()
	if !ok {
		t.Fatal("no version is qualified for LocalNet configs")
	}
	if want := "a new instance on " + version + ", the newest version qualified for LocalNet configs"; !strings.Contains(UpCommand(nil).Long, want) {
		t.Errorf("help lacks %q", want)
	}
}

func TestUpProfileFlagParses(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want []string
	}{
		{"none", []string{"--name", "alpha"}, nil},
		{"none (positional)", []string{"alpha"}, nil},
		{"prometheus only", []string{"--name", "a", "--profile", "prometheus"}, []string{"prometheus"}},
		{"grafana only", []string{"--name", "a", "--profile", "grafana"}, []string{"grafana"}},
		{"both via repeat", []string{"--name", "a", "--profile", "prometheus", "--profile", "grafana"},
			[]string{"prometheus", "grafana"}},
		{"both via comma", []string{"--name", "a", "--profile", "prometheus,grafana"},
			[]string{"prometheus", "grafana"}},
		{"legacy umbrella", []string{"--name", "a", "--profile", "observability"}, []string{"observability"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := UpCommand(Feature().Profiles)
			cmd.RunE = nil
			if err := cmd.ParseFlags(tc.argv); err != nil {
				t.Fatalf("parse %v: %v", tc.argv, err)
			}
			got, err := cmd.Flags().GetStringSlice("profile")
			if err != nil {
				t.Fatalf("get profile: %v", err)
			}
			if !equalStrings(got, tc.want) {
				t.Errorf("argv=%v → profiles=%v; want %v", tc.argv, got, tc.want)
			}
		})
	}
}

func TestUpHasNoStartAlias(t *testing.T) {
	cmd := UpCommand(Feature().Profiles)
	for _, a := range cmd.Aliases {
		if a == "start" {
			t.Fatal("`up` must not alias 'start' — it's a standalone command now")
		}
	}
}

func TestUpRejectsPositionalAndFlag(t *testing.T) {
	cmd := UpCommand(Feature().Profiles)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"mynet", "--name", "mynet"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error when both positional and --name are provided")
	}
	if !strings.Contains(out.String(), "not both") {
		t.Errorf("expected 'not both' error, got %q", out.String())
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestUpTakesTheNameFromTheConfig(t *testing.T) {
	named := &localnetconfig.Input{YAML: []byte("version: 1\nname: from-file\n")}
	unnamed := &localnetconfig.Input{YAML: []byte("version: 1\n")}
	for _, tc := range []struct {
		args []string
		in   *localnetconfig.Input
		want string
		err  string
	}{
		{nil, named, "from-file", ""},
		{[]string{"lab"}, named, "lab", ""},
		{[]string{"--name", "lab"}, named, "lab", ""},
		{nil, unnamed, "", "or set name in the LocalNet config"},
		{nil, nil, "", "instance name required"},
	} {
		cmd := UpCommand(Feature().Profiles)
		if err := cmd.ParseFlags(tc.args); err != nil {
			t.Fatal(err)
		}
		got, err := upName(cmd, cmd.Flags().Args(), tc.in)
		if got != tc.want || (tc.err == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%v: %q, %v", tc.args, got, err)
		}
	}
}
