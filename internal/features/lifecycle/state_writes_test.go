package lifecycle

import (
	"errors"
	"reflect"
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

func requireLockHeld(t *testing.T, name string) {
	t.Helper()
	if release, err := registry.Lock(name); err == nil {
		release()
		t.Error("instance lock was free while create ran")
	}
}

func TestPutParty_WritesCreatedPartyUnderLock(t *testing.T) {
	seedStoppedInstance(t, "demo")
	bob := registry.PartyRef{Alias: "bob", PartyID: "bob::1"}

	got, err := PutParty("demo", func(state *registry.State) (registry.PartyRef, error) {
		requireLockHeld(t, "demo")
		if state.Name != "demo" {
			t.Errorf("create saw state for %q, want demo", state.Name)
		}
		return bob, nil
	})
	if err != nil || got != bob {
		t.Fatalf("PutParty = %+v, %v; want %+v, nil", got, err, bob)
	}
	if stored := readState(t, "demo").Parties["bob"]; stored != bob {
		t.Fatalf("stored party = %+v, want %+v", stored, bob)
	}
}

func TestPutParty_SkipsWriteWhenCreateFails(t *testing.T) {
	seedStoppedInstance(t, "demo")
	abort := errors.New("abort")
	_, err := PutParty("demo", func(*registry.State) (registry.PartyRef, error) {
		return registry.PartyRef{Alias: "bob", PartyID: "bob::1"}, abort
	})
	if !errors.Is(err, abort) {
		t.Fatalf("err = %v, want abort", err)
	}
	if _, ok := readState(t, "demo").Parties["bob"]; ok {
		t.Fatal("bob registered although create failed")
	}
}

func TestPutParty_MissingInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	_, err := PutParty("ghost", func(*registry.State) (registry.PartyRef, error) {
		t.Error("create called for a missing instance")
		return registry.PartyRef{Alias: "bob"}, nil
	})
	if !errors.Is(err, registry.ErrNotFound) || !strings.HasPrefix(err.Error(), "read instance state: ") {
		t.Fatalf("err = %v, want wrapped registry.ErrNotFound", err)
	}
}

func TestPutPartyAndPutToken_BusyInstanceFailsBeforeCreate(t *testing.T) {
	seedStoppedInstance(t, "demo")
	release, err := registry.Lock("demo")
	if err != nil {
		t.Fatalf("registry.Lock: %v", err)
	}
	defer release()

	_, partyErr := PutParty("demo", func(*registry.State) (registry.PartyRef, error) {
		t.Error("PutParty ran create while another op held the instance lock")
		return registry.PartyRef{Alias: "bob", PartyID: "bob::1"}, nil
	})
	_, tokenErr := PutToken("demo", func(*registry.State) (registry.TokenRef, error) {
		t.Error("PutToken ran create while another op held the instance lock")
		return registry.TokenRef{Symbol: "DMO"}, nil
	})
	for name, err := range map[string]error{"PutParty": partyErr, "PutToken": tokenErr} {
		if err == nil || !strings.HasPrefix(err.Error(), "acquire instance lock: ") {
			t.Errorf("%s err = %v, want acquire instance lock failure", name, err)
		}
	}
	state := readState(t, "demo")
	if len(state.Parties) != 0 || len(state.Tokens) != 0 {
		t.Fatalf("busy instance state changed: parties=%v tokens=%v", state.Parties, state.Tokens)
	}
}

func TestDeleteParty(t *testing.T) {
	seedStoppedInstance(t, "demo")
	if err := SeedRoleParty("demo", registry.PartyRef{Alias: "bob", PartyID: "bob::1"}); err != nil {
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

func TestPutToken_WritesCreatedTokenUnderLock(t *testing.T) {
	seedStoppedInstance(t, "demo")
	ref := registry.TokenRef{Name: "Demo", Symbol: "DMO", InstrumentID: "DMO"}

	got, err := PutToken("demo", func(state *registry.State) (registry.TokenRef, error) {
		requireLockHeld(t, "demo")
		if state.Name != "demo" {
			t.Errorf("create saw state for %q, want demo", state.Name)
		}
		return ref, nil
	})
	if err != nil || got != ref {
		t.Fatalf("PutToken = %+v, %v; want %+v, nil", got, err, ref)
	}
	if stored := readState(t, "demo").Tokens["DMO"]; stored != ref {
		t.Fatalf("stored token = %+v, want %+v", stored, ref)
	}
}

func TestPutToken_SkipsWriteWhenCreateFails(t *testing.T) {
	seedStoppedInstance(t, "demo")
	abort := errors.New("abort")
	_, err := PutToken("demo", func(*registry.State) (registry.TokenRef, error) {
		return registry.TokenRef{Symbol: "DMO"}, abort
	})
	if !errors.Is(err, abort) {
		t.Fatalf("err = %v, want abort", err)
	}
	if _, ok := readState(t, "demo").Tokens["DMO"]; ok {
		t.Fatal("DMO registered although create failed")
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

func TestStateWriters_KeepSchemaV2Fields(t *testing.T) {
	seedStoppedInstance(t, "demo")
	seeded := readState(t, "demo")
	seeded.Topology = registry.BuiltinTopology(seeded.SpliceVersion, []string{"multi-sync"}, nil, nil)
	seeded.HostBinding = &registry.HostBinding{Mode: "lan", IP: "192.0.2.10"}
	seeded.GeneratedFiles = []registry.GeneratedFile{{Path: "containers.yaml", SHA256: "sha256:abc", Generator: "container-rename"}}
	seeded.DevKitVersion = "1.4.0"
	seeded.LastUpTimings = []registry.StepTiming{{Step: "preflight", Ms: 300}}
	seeded.OneShotServices = []string{"multi-sync-startup"}
	seeded.SynchronizersBootstrapped = true
	if err := registry.Write(seeded); err != nil {
		t.Fatalf("seed v2 fields: %v", err)
	}
	want := readState(t, "demo")

	if _, err := PutParty("demo", func(*registry.State) (registry.PartyRef, error) {
		return registry.PartyRef{Alias: "bob", PartyID: "bob::1"}, nil
	}); err != nil {
		t.Fatalf("PutParty: %v", err)
	}
	if _, err := PutToken("demo", func(*registry.State) (registry.TokenRef, error) {
		return registry.TokenRef{Symbol: "USD"}, nil
	}); err != nil {
		t.Fatalf("PutToken: %v", err)
	}
	if err := MarkStatus(readState(t, "demo"), registry.StatusRunning); err != nil {
		t.Fatalf("MarkStatus: %v", err)
	}

	got := readState(t, "demo")
	if !reflect.DeepEqual(got.Topology, want.Topology) {
		t.Errorf("topology = %+v, want %+v", got.Topology, want.Topology)
	}
	if !reflect.DeepEqual(got.HostBinding, want.HostBinding) || got.DevKitVersion != "1.4.0" ||
		!reflect.DeepEqual(got.GeneratedFiles, want.GeneratedFiles) ||
		!reflect.DeepEqual(got.LastUpTimings, want.LastUpTimings) ||
		!reflect.DeepEqual(got.OneShotServices, want.OneShotServices) || !got.SynchronizersBootstrapped {
		t.Errorf("schema v2 fields lost through the engine writers: %+v", got)
	}
}
