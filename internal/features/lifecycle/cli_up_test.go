package lifecycle

import (
	"bytes"
	"strings"
	"testing"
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
