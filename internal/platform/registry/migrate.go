package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const v1BackupName = "state.v1.json"

func migrateV1(s *State) *State {
	m := *s
	m.SchemaVersion = SchemaVersion
	ensureV2(&m)
	return &m
}

func ensureV2(s *State) {
	if s.Topology == nil {
		s.Topology = BuiltinTopology(s.SpliceVersion, s.Profiles, s.Ports, s.Credentials)
	}
	if s.HostBinding == nil {
		s.HostBinding = &HostBinding{Mode: HostBindingLoopback}
	}
	if s.Host == nil {
		s.Host = &Host{Kind: HostKindLocal}
	}
	s.Topology.SyncBuiltinParticipants(s.Ports, s.Credentials)
}

func backupV1(dir, statePath string) error {
	data, err := os.ReadFile(statePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", statePath, err)
	}
	var head struct {
		SchemaVersion int `json:"schema_version"`
	}
	if json.Unmarshal(data, &head) != nil || head.SchemaVersion != 1 {
		return nil
	}
	backup := filepath.Join(dir, v1BackupName)
	if _, err := os.Stat(backup); err == nil {
		return nil
	}
	if err := atomicWrite(backup, data, 0o600); err != nil {
		return fmt.Errorf("back up v1 state to %s: %w", backup, err)
	}
	return nil
}
