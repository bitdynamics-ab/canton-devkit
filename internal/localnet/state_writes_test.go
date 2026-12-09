package localnet

import (
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedStoppedInstance(t *testing.T, name string) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	state := registry.NewState(name, "0.6.4")
	state.Status = registry.StatusStopped
	if err := registry.Write(state); err != nil {
		t.Fatalf("seed registry.Write: %v", err)
	}
}

func readState(t *testing.T, name string) *registry.State {
	t.Helper()
	state, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	return state
}

func TestPutParty_PersistsAndRefusesTakenAlias(t *testing.T) {
	seedStoppedInstance(t, "demo")
	bob := registry.PartyRef{Alias: "bob", PartyID: "bob::1"}

	if added, err := PutParty("demo", bob); err != nil || !added {
		t.Fatalf("PutParty = %v, %v; want true, nil", added, err)
	}
	if got := readState(t, "demo").Parties["bob"]; got != bob {
		t.Fatalf("stored party = %+v, want %+v", got, bob)
	}

	if added, err := PutParty("demo", registry.PartyRef{Alias: "bob", PartyID: "bob::2"}); err != nil || added {
		t.Fatalf("second PutParty = %v, %v; want false, nil", added, err)
	}
	if got := readState(t, "demo").Parties["bob"].PartyID; got != "bob::1" {
		t.Fatalf("taken alias overwritten: party id = %q", got)
	}
}

func TestPutParty_MissingInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	_, err := PutParty("ghost", registry.PartyRef{Alias: "bob"})
	if !errors.Is(err, registry.ErrNotFound) || !strings.HasPrefix(err.Error(), "read instance state: ") {
		t.Fatalf("err = %v, want wrapped registry.ErrNotFound", err)
	}
}

func TestDeleteParty(t *testing.T) {
	seedStoppedInstance(t, "demo")
	if _, err := PutParty("demo", registry.PartyRef{Alias: "bob", PartyID: "bob::1"}); err != nil {
		t.Fatal(err)
	}

	if removed, err := DeleteParty("demo", "bob"); err != nil || !removed {
		t.Fatalf("DeleteParty = %v, %v; want true, nil", removed, err)
	}
	if _, ok := readState(t, "demo").Parties["bob"]; ok {
		t.Fatal("bob still registered after DeleteParty")
	}
	if removed, err := DeleteParty("demo", "bob"); err != nil || removed {
		t.Fatalf("DeleteParty of unknown alias = %v, %v; want false, nil", removed, err)
	}
}

func TestSeedRoleParty_SkipsTakenRoleAndAliasedParty(t *testing.T) {
	seedStoppedInstance(t, "demo")
	seed := registry.PartyRef{Alias: "app-user", PartyID: "app_user::1", Role: "app-user", IsLocal: true}

	if err := SeedRoleParty("demo", seed); err != nil {
		t.Fatalf("SeedRoleParty: %v", err)
	}
	if got := readState(t, "demo").Parties["app-user"]; got != seed {
		t.Fatalf("seeded party = %+v, want %+v", got, seed)
	}

	if err := SeedRoleParty("demo", registry.PartyRef{Alias: "app-user", PartyID: "other::1"}); err != nil {
		t.Fatalf("SeedRoleParty: %v", err)
	}
	if got := readState(t, "demo").Parties["app-user"].PartyID; got != "app_user::1" {
		t.Fatalf("taken role alias overwritten: party id = %q", got)
	}

	if err := SeedRoleParty("demo", registry.PartyRef{Alias: "sv", PartyID: "app_user::1"}); err != nil {
		t.Fatalf("SeedRoleParty: %v", err)
	}
	if _, ok := readState(t, "demo").Parties["sv"]; ok {
		t.Fatal("seeded a second alias for an already-aliased party")
	}
}

func TestPutToken_PersistsAndRefusesTakenSymbol(t *testing.T) {
	seedStoppedInstance(t, "demo")
	ref := registry.TokenRef{Name: "Demo", Symbol: "DMO", InstrumentID: "DMO"}

	if added, err := PutToken("demo", ref); err != nil || !added {
		t.Fatalf("PutToken = %v, %v; want true, nil", added, err)
	}
	if got := readState(t, "demo").Tokens["DMO"]; got != ref {
		t.Fatalf("stored token = %+v, want %+v", got, ref)
	}
	if added, err := PutToken("demo", registry.TokenRef{Symbol: "DMO", Name: "Other"}); err != nil || added {
		t.Fatalf("second PutToken = %v, %v; want false, nil", added, err)
	}
	if got := readState(t, "demo").Tokens["DMO"].Name; got != "Demo" {
		t.Fatalf("taken symbol overwritten: name = %q", got)
	}
}

func TestRestoreState_WritesRestoredStateUnderLock(t *testing.T) {
	seedStoppedInstance(t, "demo")
	err := RestoreState("demo", func() (*registry.State, error) {
		if release, lockErr := registry.Lock("demo"); lockErr == nil {
			release()
			t.Error("instance lock was free while restore ran")
		}
		restored := registry.NewState("demo", "0.6.5")
		restored.Status = registry.StatusStopped
		return restored, nil
	})
	if err != nil {
		t.Fatalf("RestoreState: %v", err)
	}
	if got := readState(t, "demo").SpliceVersion; got != "0.6.5" {
		t.Fatalf("SpliceVersion = %q, want 0.6.5", got)
	}
}

func TestRestoreState_SkipsWriteWhenRestoreFails(t *testing.T) {
	seedStoppedInstance(t, "demo")
	abort := errors.New("abort")
	err := RestoreState("demo", func() (*registry.State, error) {
		return registry.NewState("demo", "0.6.5"), abort
	})
	if !errors.Is(err, abort) {
		t.Fatalf("err = %v, want abort", err)
	}
	if got := readState(t, "demo").SpliceVersion; got != "0.6.4" {
		t.Fatalf("SpliceVersion = %q, want unchanged 0.6.4", got)
	}
}

func TestMarkStatus(t *testing.T) {
	seedStoppedInstance(t, "demo")
	state := readState(t, "demo")
	if err := MarkStatus(state, registry.StatusStopping); err != nil {
		t.Fatalf("MarkStatus: %v", err)
	}
	if state.Status != registry.StatusStopping {
		t.Fatalf("in-memory status = %q, want stopping", state.Status)
	}
	if got := readState(t, "demo").Status; got != registry.StatusStopping {
		t.Fatalf("on-disk status = %q, want stopping", got)
	}
}
