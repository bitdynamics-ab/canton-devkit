package registry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func installV1Fixture(t *testing.T) []byte {
	t.Helper()
	useTmpRoot(t)
	data, err := os.ReadFile(filepath.Join("testdata", "state.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(DataDirFor("fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PathFor("fixture"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestMigrateV1_MatchesGolden(t *testing.T) {
	installV1Fixture(t)
	s, err := Read("fixture")
	if err != nil {
		t.Fatalf("Read v1 fixture: %v", err)
	}
	got, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	golden := filepath.Join("testdata", "state.v2.golden.json")
	if os.Getenv("DEVKIT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (regenerate with DEVKIT_UPDATE_GOLDEN=1): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("migrated v1 state drifted from %s (regenerate with DEVKIT_UPDATE_GOLDEN=1)\n--- got ---\n%s", golden, got)
	}
}

func TestMigrateV1_KeepsLegacyMapsAndSynthesisesBuiltins(t *testing.T) {
	installV1Fixture(t)
	s, err := Read("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if s.SchemaVersion != SchemaVersion {
		t.Errorf("schema_version = %d, want %d", s.SchemaVersion, SchemaVersion)
	}
	if s.Ports["participant_ledger_app-user"] != 61123 || s.Credentials["sv"].JWT != "eyJ.fixture-sv.sig" {
		t.Error("legacy ports and credentials maps must survive migration")
	}
	if got := s.Topology.ParticipantNames(); !reflect.DeepEqual(got, []string{"app-provider", "app-user", "sv"}) {
		t.Errorf("participants = %v", got)
	}
	sv := s.Topology.Participants[2]
	if sv.Kind != ParticipantKindSV || sv.Ports["ledger"] != 61129 || sv.InternalPorts["ledger"] != 4901 ||
		sv.Auth.JWT != "eyJ.fixture-sv.sig" || sv.Auth.Mode != AuthModeLocalNetHS256 {
		t.Errorf("sv participant = %+v", sv)
	}
	if s.HostBinding == nil || s.HostBinding.Mode != HostBindingLoopback {
		t.Errorf("host_binding = %+v", s.HostBinding)
	}
	if s.Host == nil || s.Host.Kind != HostKindLocal {
		t.Errorf("host = %+v", s.Host)
	}
}

func TestMigrateV1_DoesNotMutateInput(t *testing.T) {
	in := &State{SchemaVersion: 1, Name: "pure", SpliceVersion: "0.8.1"}
	out := migrateV1(in)
	if in.SchemaVersion != 1 || in.Topology != nil || in.HostBinding != nil {
		t.Errorf("migrateV1 changed its input: %+v", in)
	}
	if out.SchemaVersion != SchemaVersion || out.Topology == nil {
		t.Errorf("migrateV1 output = %+v", out)
	}
}

func TestWrite_BacksUpV1BytesOnFirstPersist(t *testing.T) {
	original := installV1Fixture(t)
	s, err := Read("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(s); err != nil {
		t.Fatalf("Write: %v", err)
	}
	backup := filepath.Join(DataDirFor("fixture"), "state.v1.json")
	got, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("backup not written: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Error("state.v1.json does not hold the original v1 bytes")
	}
	if info, err := os.Stat(backup); err == nil && info.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Errorf("backup mode = %v, want 0600", info.Mode().Perm())
	}
	onDisk, err := os.ReadFile(PathFor("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), `"schema_version": 2`) || !strings.Contains(string(onDisk), `"topology"`) {
		t.Errorf("state.json was not rewritten as v2:\n%s", onDisk)
	}

	s.Status = StatusRunning
	if err := Write(s); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(backup)
	if !bytes.Equal(again, original) {
		t.Error("a later write replaced the v1 backup")
	}
}

func TestWrite_NoBackupForFreshV2State(t *testing.T) {
	useTmpRoot(t)
	if err := Write(NewState("fresh", "0.10.2")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(DataDirFor("fresh"), "state.v1.json")); !os.IsNotExist(err) {
		t.Errorf("unexpected v1 backup for a fresh instance: %v", err)
	}
}

func TestWrite_RefusesNewerSchema(t *testing.T) {
	useTmpRoot(t)
	s := NewState("future", "0.10.2")
	s.SchemaVersion = SchemaVersion + 1
	if err := Write(s); err == nil {
		t.Error("Write accepted a state newer than this DevKit")
	}
}

func TestWrite_KeepsBuiltinParticipantsInStepWithLegacyMaps(t *testing.T) {
	useTmpRoot(t)
	s := NewState("sync", "0.10.2")
	if err := Write(s); err != nil {
		t.Fatal(err)
	}
	s.Ports["participant_json_app-user"] = 41975
	s.Credentials["app-user"] = Credential{Role: "app-user", User: "ledger-api-user", Audience: "aud", JWT: "eyJ.new.sig"}
	if err := Write(s); err != nil {
		t.Fatal(err)
	}
	got, err := Read("sync")
	if err != nil {
		t.Fatal(err)
	}
	au := got.Topology.Participants[1]
	if au.Name != "app-user" || au.Ports["json"] != 41975 || au.Auth.JWT != "eyJ.new.sig" {
		t.Errorf("app-user participant = %+v", au)
	}
}
