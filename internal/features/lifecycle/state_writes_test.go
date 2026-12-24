package lifecycle

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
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
	err := RestoreState("demo", func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		if release, lockErr := registry.Lock("demo"); lockErr == nil {
			release()
			t.Error("instance lock was free while restore ran")
		}
		restored := registry.NewState("demo", "0.6.5")
		restored.Status = registry.StatusStopped
		return restored, nil, nil
	})
	if err != nil {
		t.Fatalf("RestoreState: %v", err)
	}
	if got := readState(t, "demo").SpliceVersion; got != "0.6.5" {
		t.Fatalf("SpliceVersion = %q, want 0.6.5", got)
	}
}

func TestRestoreState_MarksContainersThatAreNotTheRestoredOnes(t *testing.T) {
	multiSync := []string{multiSyncProfile}
	for _, tc := range []struct {
		name            string
		prior, restored func(*registry.State)
		want            bool
	}{
		{name: "its own snapshot"},
		{name: "its own snapshot, with the identity recorded", restored: func(s *registry.State) { s.Identity = "demo" }},
		{name: "its own snapshot, from before the topology was recorded",
			prior: func(s *registry.State) { s.Profiles, s.Topology = multiSync, nil }, restored: func(s *registry.State) { s.Profiles = multiSync }},
		{name: "the snapshot of another instance", restored: func(s *registry.State) { s.Identity = "ci-main" }, want: true},
		{name: "the same snapshot again",
			prior: func(s *registry.State) { s.Identity = "ci-main" }, restored: func(s *registry.State) { s.Identity = "ci-main" }},
		{name: "the same snapshot again before the containers were recreated",
			prior: func(s *registry.State) { s.Identity, s.RecreateContainers = "ci-main", true }, restored: func(s *registry.State) { s.Identity = "ci-main" }, want: true},
		{name: "its own snapshot after another one",
			prior: func(s *registry.State) { s.Identity = "ci-main" }, restored: func(s *registry.State) { s.Identity = "demo" }, want: true},
		{name: "another Splice version", restored: func(s *registry.State) { s.SpliceVersion = "0.6.5" }, want: true},
		{name: "another topology", restored: func(s *registry.State) { s.Profiles = multiSync }, want: true},
		{name: "after a load that failed", prior: func(s *registry.State) { s.RestorePending = true }, want: true},
		{name: "marks in the archive", restored: func(s *registry.State) { s.RecreateContainers, s.RestorePending = true, true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedStoppedInstance(t, "demo")
			prior := readState(t, "demo")
			if tc.prior != nil {
				tc.prior(prior)
			}
			if err := registry.Write(prior); err != nil {
				t.Fatal(err)
			}
			if err := RestoreState("demo", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
				restored := registry.NewState("demo", "0.6.4")
				if tc.restored != nil {
					tc.restored(restored)
				}
				return restored, nil, startLoad()
			}); err != nil {
				t.Fatal(err)
			}
			if got := readState(t, "demo"); got.RecreateContainers != tc.want || got.RestorePending {
				t.Errorf("recreate %v, pending %v; want %v, false", got.RecreateContainers, got.RestorePending, tc.want)
			}
		})
	}
}

func TestRestoreState_KeepsTheFilesOfTheInstance(t *testing.T) {
	for _, identity := range []string{"demo", "ci-main"} {
		t.Run("a snapshot with the identity "+identity, func(t *testing.T) {
			seedStoppedInstance(t, "demo")
			own := readState(t, "demo")
			own.ProjectDir, own.DataDir = "/own/splice", "/own/demo"
			own.ComposeFiles = []string{"compose.yaml", "/own/demo/containers.yaml"}
			own.GeneratedFiles = []registry.GeneratedFile{{Path: "containers.yaml", SHA256: "sha256:01", Generator: "container-rename"}}
			own.HostBinding = &registry.HostBinding{Mode: registry.HostBindingLoopback}
			if err := registry.Write(own); err != nil {
				t.Fatal(err)
			}

			if err := RestoreState("demo", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
				restored := registry.NewState("demo", "0.6.4")
				restored.Identity = identity
				restored.ProjectDir, restored.DataDir = "/elsewhere/splice", "/elsewhere/ci-main"
				restored.ComposeFiles = []string{"compose.yaml", "/elsewhere/ci-main/containers.yaml"}
				restored.GeneratedFiles = []registry.GeneratedFile{{Path: "containers.yaml", SHA256: "sha256:02", Generator: "container-rename"}}
				restored.HostBinding = &registry.HostBinding{Mode: registry.HostBindingAll}
				return restored, nil, startLoad()
			}); err != nil {
				t.Fatal(err)
			}

			got := readState(t, "demo")
			if got.ProjectDir != own.ProjectDir || got.DataDir != own.DataDir {
				t.Errorf("project dir %s, data dir %s; want %s, %s", got.ProjectDir, got.DataDir, own.ProjectDir, own.DataDir)
			}
			if !slices.Equal(got.ComposeFiles, own.ComposeFiles) || !slices.Equal(got.GeneratedFiles, own.GeneratedFiles) {
				t.Errorf("compose files %v, generated files %v; want %v, %v", got.ComposeFiles, got.GeneratedFiles, own.ComposeFiles, own.GeneratedFiles)
			}
			if *got.HostBinding != *own.HostBinding {
				t.Errorf("host binding %+v, want %+v", *got.HostBinding, *own.HostBinding)
			}
		})
	}
}

func TestRestoreState_ReadsTheProfilesOfAnOldRecordFromItsOwnFiles(t *testing.T) {
	base := []string{"sv", "app-provider", "app-user", "swagger-ui"}
	plain, observed := []string{"compose.yaml"}, []string{"compose.yaml", "/data/observability.yaml"}
	for _, tc := range []struct {
		name            string
		prior, restored []string
		want            []string
	}{
		{"only the snapshot has the sidecars", plain, observed, append(slices.Clone(base), ObservabilityProfileName)},
		{"only the instance has the sidecars", observed, plain, base},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedStoppedInstance(t, "demo")
			prior := readState(t, "demo")
			prior.ComposeFiles = tc.prior
			if err := registry.Write(prior); err != nil {
				t.Fatal(err)
			}
			if err := RestoreState("demo", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
				restored := registry.NewState("demo", "0.6.4")
				restored.ComposeFiles = tc.restored
				return restored, nil, startLoad()
			}); err != nil {
				t.Fatal(err)
			}
			if got := savedProfiles(readState(t, "demo")); !slices.Equal(got, tc.want) {
				t.Errorf("the next up runs %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRestoreState_IsPendingFromTheStartOfTheLoad(t *testing.T) {
	failed := errors.New("psql restore failed")
	for _, tc := range []struct {
		name    string
		restore func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error)
		pending bool
	}{
		{"refused before the load", func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error) { return nil, nil, failed }, false},
		{"failed in the load", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
			if err := startLoad(); err != nil {
				t.Error(err)
			}
			if !readState(t, "demo").RestorePending {
				t.Error("the record does not say that the load started")
			}
			return nil, nil, failed
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedStoppedInstance(t, "demo")
			before, err := os.ReadFile(registry.PathFor("demo"))
			if err != nil {
				t.Fatal(err)
			}
			if err := RestoreState("demo", tc.restore); !errors.Is(err, failed) {
				t.Fatalf("err = %v", err)
			}
			after, err := os.ReadFile(registry.PathFor("demo"))
			if err != nil {
				t.Fatal(err)
			}
			if !tc.pending && !bytes.Equal(before, after) {
				t.Errorf("the record changed\nfrom %s\nto   %s", before, after)
			}
			if s := readState(t, "demo"); s.RestorePending != tc.pending || s.Status != registry.StatusStopped || s.SpliceVersion != "0.6.4" {
				t.Errorf("pending %v, status %s, Splice %s", s.RestorePending, s.Status, s.SpliceVersion)
			}
		})
	}
}

func TestRestoreState_StaysPendingWhenTheConfigFilesCannotBeReplaced(t *testing.T) {
	for name, config := range map[string]*snapshotfile.ConfigFiles{
		"by the ones of the snapshot": {YAML: []byte(labConfig), Plan: []byte("{}")},
		"by none":                     nil,
	} {
		t.Run(name, func(t *testing.T) {
			seedStoppedInstance(t, "demo")
			blocked := filepath.Join(configDir("demo"), localnetconfig.InputFile)
			if err := os.MkdirAll(filepath.Join(blocked, "kept"), 0o755); err != nil {
				t.Fatal(err)
			}

			err := RestoreState("demo", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
				return registry.NewState("demo", "0.6.5"), config, startLoad()
			})

			if err == nil || !strings.Contains(err.Error(), `replace the LocalNet config of "demo"`) || !strings.Contains(err.Error(), blocked) {
				t.Errorf("err = %v", err)
			}
			if s := readState(t, "demo"); !s.RestorePending || s.SpliceVersion != "0.6.4" {
				t.Errorf("pending %v, Splice %s", s.RestorePending, s.SpliceVersion)
			}
			if err := (&UpOptions{Name: "demo"}).refuseOnRecord(); err == nil || err.Error() != errRestorePending("demo").Error() {
				t.Errorf("up says %v", err)
			}
		})
	}
}

func TestRestoreState_DoesNotStartALoadWithoutARecord(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	err := RestoreState("ghost", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		return nil, nil, startLoad()
	})
	if !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	requireNoRecord(t, "ghost")
}

func TestRestoreState_SkipsWriteWhenRestoreFails(t *testing.T) {
	seedStoppedInstance(t, "demo")
	abort := errors.New("abort")
	err := RestoreState("demo", func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		return registry.NewState("demo", "0.6.5"), nil, abort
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
