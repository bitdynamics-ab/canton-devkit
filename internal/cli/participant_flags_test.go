package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participantflag"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func TestParticipantFlags_AliasesStayHiddenEverywhere(t *testing.T) {
	root := New(io.Discard, io.Discard, "test", "").buildRoot()
	seen := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		local := c.LocalNonPersistentFlags()
		for _, alias := range participantflag.Aliases {
			f := local.Lookup(alias)
			if f == nil {
				continue
			}
			if !f.Hidden {
				t.Errorf("%s: --%s is visible", c.CommandPath(), alias)
			}
			p := local.Lookup(participantflag.Name)
			if p == nil {
				t.Errorf("%s: --%s without --%s", c.CommandPath(), alias, participantflag.Name)
				continue
			}
			if p.DefValue != f.DefValue {
				t.Errorf("%s: --%s default %q differs from --%s default %q", c.CommandPath(), alias, f.DefValue, participantflag.Name, p.DefValue)
			}
		}
		if local.Lookup(participantflag.Name) != nil {
			seen++
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	if seen < 30 {
		t.Errorf("found --participant on %d commands, want every former --role command", seen)
	}
}

func TestParticipantFlags_ConflictingAliasesFail(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	var stderr bytes.Buffer
	code := New(io.Discard, &stderr, "test", "").Run([]string{
		"localnet", "contracts", "ls", "--name", "p3-none", "--role", "sv", "--participant", "app-user",
	})
	if code == 0 {
		t.Fatal("want a non-zero exit for conflicting --role and --participant")
	}
	if got := stderr.String(); !strings.Contains(got, `conflicts with --role "sv"`) {
		t.Errorf("stderr = %q", got)
	}
}

func TestRunLocalnetParticipants(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(registry.NewState("p3-one", "0.10.4")); err != nil {
		t.Fatal(err)
	}

	var out, errw bytes.Buffer
	if code := New(&out, &errw, "test", "").Run([]string{"localnet", "participants", "p3-one", "--format", "json"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	var got types.ParticipantsResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode %q: %v", out.String(), err)
	}
	var names []string
	for _, p := range got.Participants {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "app-provider,app-user,sv" {
		t.Errorf("participants = %v", names)
	}

	for _, args := range [][]string{
		{"localnet", "participants", "p3-one", "--format", "yaml"},
		{"localnet", "participants", "p3-one", "--name", "p3-one"},
		{"localnet", "participants", "Bad_Name"},
	} {
		errw.Reset()
		if code := New(io.Discard, &errw, "test", "").Run(args); code == 0 {
			t.Errorf("%v: exit 0, want a user error", args)
		}
	}
}
