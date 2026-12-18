package participantflag

import (
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

func parse(t *testing.T, def string, args ...string) (string, error) {
	t.Helper()
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	fs.SetOutput(new(strings.Builder))
	var got string
	Var(fs, &got, def, "Participant to act as.")
	err := fs.Parse(args)
	return got, err
}

func TestVar(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    string
		wantErr string
	}{
		{"default", nil, "app-provider", ""},
		{"participant", []string{"--participant", "sv"}, "sv", ""},
		{"role alias", []string{"--role", "app-user"}, "app-user", ""},
		{"validator alias", []string{"--validator", "alpha"}, "alpha", ""},
		{"agreeing aliases", []string{"--role", "sv", "--participant", "sv"}, "sv", ""},
		{"repeated flag keeps the last", []string{"--participant", "sv", "--participant", "app-user"}, "app-user", ""},
		{"conflict", []string{"--role", "sv", "--participant", "app-user"}, "", `conflicts with --role "sv"`},
		{"conflict with validator", []string{"--participant", "sv", "--validator", "alpha"}, "", `conflicts with --participant "sv"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parse(t, "app-provider", c.args...)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("value = %q, want %q", got, c.want)
			}
		})
	}
}

func TestVar_AliasesAreHiddenAndShareTheDefault(t *testing.T) {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	var got string
	Var(fs, &got, "app-provider", "Participant to act as.")
	if f := fs.Lookup(Name); f.Hidden || f.DefValue != "app-provider" {
		t.Errorf("--participant hidden=%v default=%q", f.Hidden, f.DefValue)
	}
	for _, alias := range Aliases {
		f := fs.Lookup(alias)
		if !f.Hidden || f.DefValue != "app-provider" {
			t.Errorf("--%s hidden=%v default=%q", alias, f.Hidden, f.DefValue)
		}
	}
	usage := fs.FlagUsages()
	if !strings.Contains(usage, `--participant string   Participant to act as. (default "app-provider")`) {
		t.Errorf("usage:\n%s", usage)
	}
	if strings.Contains(usage, "--role") || strings.Contains(usage, "--validator") {
		t.Errorf("aliases leak into usage:\n%s", usage)
	}
}
