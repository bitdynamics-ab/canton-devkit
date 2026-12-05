package token

import (
	"reflect"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
)

func TestPartyNewHasASynchronizerFlag(t *testing.T) {
	cmd := buildPartyNew()
	if err := cmd.ParseFlags([]string{"--instance", "demo", "--synchronizer", "global", "--synchronizer", "app-synchronizer"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := cmd.Flags().GetStringSlice("synchronizer"); !reflect.DeepEqual(got, []string{"global", "app-synchronizer"}) {
		t.Errorf("synchronizer = %q", got)
	}
}

func TestPartyNewSummaryNamesTheSynchronizer(t *testing.T) {
	ref := &registry.PartyRef{Alias: "bob", PartyID: "bob::1220", Role: "app-user"}
	if got := partyNewSummary(ref); got != `Registered party "bob" → bob::1220 (role app-user).` {
		t.Errorf("summary = %q", got)
	}
	ref.Synchronizers = []string{"app-synchronizer"}
	if got := partyNewSummary(ref); got != `Registered party "bob" → bob::1220 (role app-user, synchronizer app-synchronizer).` {
		t.Errorf("summary = %q", got)
	}
	ref.Synchronizers = []string{"global", "app-synchronizer"}
	if got := partyNewSummary(ref); got != `Registered party "bob" → bob::1220 (role app-user, synchronizers global, app-synchronizer).` {
		t.Errorf("summary = %q", got)
	}
}

func TestPartyTableAddsTheSynchronizerColumnOnlyWhenRecorded(t *testing.T) {
	labels := func(cols []term.Column) []string {
		out := make([]string, 0, len(cols))
		for _, c := range cols {
			out = append(out, c.Label)
		}
		return out
	}
	plain := []registry.PartyRef{{Alias: "app-user", Role: "app-user", PartyID: "app_user::1"}}
	cols, body := partyTable(plain)
	if !reflect.DeepEqual(labels(cols), []string{"ALIAS", "ROLE", "PARTY ID"}) || !reflect.DeepEqual(body[0], []string{"app-user", "app-user", "app_user::1"}) {
		t.Errorf("plain table = %v %v", labels(cols), body)
	}
	mixed := append(plain, registry.PartyRef{Alias: "bob", Role: "app-provider", PartyID: "bob::2", Synchronizers: []string{"global", "app-synchronizer"}})
	cols, body = partyTable(mixed)
	if !reflect.DeepEqual(labels(cols), []string{"ALIAS", "ROLE", "SYNCHRONIZERS", "PARTY ID"}) {
		t.Errorf("columns = %v", labels(cols))
	}
	if !reflect.DeepEqual(body[1], []string{"bob", "app-provider", "global, app-synchronizer", "bob::2"}) || body[0][2] != "" {
		t.Errorf("body = %v", body)
	}
}
