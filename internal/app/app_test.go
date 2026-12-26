package app

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func TestCommandsHaveDistinctRanksAndNames(t *testing.T) {
	ranks := map[[2]int]string{}
	names := map[string]bool{}
	for _, c := range Commands() {
		cmd := c.New(CLI(false))
		if cmd == nil || cmd.Name() == "" {
			t.Fatalf("command %q (section %s, rank %d) builds no named cobra command", c.Summary, c.Section, c.Rank)
		}
		key := [2]int{int(c.Section), c.Rank}
		if other, ok := ranks[key]; ok {
			t.Errorf("%s and %s share section %s rank %d; --help order would depend on folder order", other, cmd.Name(), c.Section, c.Rank)
		}
		ranks[key] = cmd.Name()
		if names[cmd.Name()] {
			t.Errorf("command %q is declared by more than one feature", cmd.Name())
		}
		names[cmd.Name()] = true
	}
}

func TestCommandsSortExtraIntoItsRank(t *testing.T) {
	extra := feature.Command{Section: feature.Lifecycle, Rank: -1, Summary: "probe", New: feature.Static(func() *cobra.Command { return &cobra.Command{Use: "probe"} })}
	commands := Commands(extra)
	if got := commands[0].Summary; got != "probe" {
		t.Fatalf("first command = %q, want the lowest-ranked extra", got)
	}
	if !slices.IsSortedFunc(commands, func(a, b feature.Command) int {
		if a.Section != b.Section {
			return int(a.Section - b.Section)
		}
		return a.Rank - b.Rank
	}) {
		t.Error("Commands is not ordered by section, then rank")
	}
}

func TestProfilesAreDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Profiles() {
		if seen[p] {
			t.Errorf("compose profile %q is declared by more than one feature", p)
		}
		seen[p] = true
	}
}

func TestOperationsAreDistinctAndLabelled(t *testing.T) {
	seen := map[types.Operation]bool{}
	for _, op := range Operations() {
		if op.Name == "" || seen[op.Name] {
			t.Errorf("operation %q is unnamed or declared by more than one feature", op.Name)
		}
		seen[op.Name] = true
		for _, step := range op.Steps {
			if step.Name == "" || step.Label == "" {
				t.Errorf("operation %s has a step without a name or label: %+v", op.Name, step)
			}
		}
	}
}

func TestCLICarriesTheAssembledProfiles(t *testing.T) {
	if got := CLI(true); !got.ViaDPM || !slices.Equal(got.Profiles, Profiles()) {
		t.Errorf("CLI(true) = %+v, want ViaDPM and Profiles() %v", got, Profiles())
	}
}

func TestMountRegistersFeatureRoutes(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/skills", nil))
	if rec.Code == http.StatusNotFound {
		t.Errorf("GET /api/skills = 404 after Mount")
	}
}
