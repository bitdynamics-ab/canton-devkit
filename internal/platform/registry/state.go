package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const SchemaVersion = 2

type Status string

const (
	StatusCreating Status = "creating"
	StatusRunning  Status = "running"
	StatusStopping Status = "stopping"
	StatusStopped  Status = "stopped"
	StatusFailed   Status = "failed"
	StatusPartial  Status = "partial"
	StatusPaused   Status = "paused"
)

type State struct {
	SchemaVersion int    `json:"schema_version"`
	Name          string `json:"name"`
	Identity      string `json:"identity,omitempty"`
	SpliceVersion string `json:"splice_version"`
	CreatedAt     string `json:"created_at"`

	ComposeProject  string   `json:"compose_project"`
	ComposeFiles    []string `json:"compose_files"`
	DockerNetwork   string   `json:"docker_network"`
	ContainerPrefix string   `json:"container_prefix"`

	Profiles []string `json:"profiles,omitempty"`

	ObservabilityMode string `json:"observability_mode,omitempty"`

	ProjectDir string `json:"project_dir"`
	DataDir    string `json:"data_dir"`

	PortBlockStart int            `json:"port_block_start"`
	Ports          map[string]int `json:"ports"`

	AlphaProtocolEnabled bool `json:"alpha_protocol_enabled"`

	Credentials map[string]Credential `json:"credentials,omitempty"`

	Tokens map[string]TokenRef `json:"tokens,omitempty"`

	Parties map[string]PartyRef `json:"parties,omitempty"`

	ImageDigests map[string]string `json:"image_digests,omitempty"`

	OneShotServices []string `json:"one_shot_services,omitempty"`

	SynchronizersBootstrapped bool `json:"synchronizers_bootstrapped,omitempty"`

	RestorePending bool `json:"restore_pending,omitempty"`

	RecreateContainers bool `json:"recreate_containers,omitempty"`

	RemovalPending bool `json:"removal_pending,omitempty"`

	Topology       *Topology       `json:"topology,omitempty"`
	HostBinding    *HostBinding    `json:"host_binding,omitempty"`
	Host           *Host           `json:"host,omitempty"`
	GeneratedFiles []GeneratedFile `json:"generated_files,omitempty"`
	DevKitVersion  string          `json:"devkit_version,omitempty"`
	LastUpTimings  []StepTiming    `json:"last_up_timings,omitempty"`

	Status            Status `json:"status"`
	LastHealthCheckAt string `json:"last_health_check_at,omitempty"`
}

type TokenRef struct {
	Name          string `json:"name"`
	Symbol        string `json:"symbol"`
	Decimals      int    `json:"decimals"`
	InitialSupply string `json:"initial_supply"`
	IssuerParty   string `json:"issuer_party"`
	InstrumentID  string `json:"instrument_id"`
	CreatedAt     string `json:"created_at"`
	Status        string `json:"status"`
}

type PartyRef struct {
	Alias     string `json:"alias"`
	PartyID   string `json:"party_id"`
	Role      string `json:"role"`
	IsLocal   bool   `json:"is_local,omitempty"`
	CreatedAt string `json:"created_at"`
}

type Credential struct {
	Role     string `json:"role"`
	User     string `json:"user"`
	Audience string `json:"audience"`
	JWT      string `json:"jwt"`
}

var ErrNotFound = errors.New("instance not registered")

var ErrInvalidName = errors.New("invalid instance name")

var ErrNewerSchema = errors.New("please upgrade canton-devkit")

var ErrBusy = errors.New("busy")

var InstanceNamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func ValidateName(name string) error {
	if !InstanceNamePattern.MatchString(name) {
		return fmt.Errorf("%w: %q must be a DNS label: 1-63 chars of [a-z0-9-], starting and ending with [a-z0-9]",
			ErrInvalidName, name)
	}
	if filepath.Clean(name) != name {
		return fmt.Errorf("%w: %q changes under filepath.Clean", ErrInvalidName, name)
	}
	root := Root()
	joined := filepath.Join(root, name)
	rel, err := filepath.Rel(root, joined)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return fmt.Errorf("%w: %q would escape registry root %s", ErrInvalidName, name, root)
	}
	return nil
}

// We deliberately use ~/.canton-devkit (not ~/.canton): the latter is
// reserved by upstream Canton tooling, and we don't want DevKit state
// to collide with — or be mistaken for — official Canton state.
func Root() string {
	if env := os.Getenv("CANTON_DEVKIT_REGISTRY"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".canton-devkit", "localnet")
	}
	return filepath.Join(home, ".canton-devkit", "localnet")
}

func PathFor(name string) string {
	if err := ValidateName(name); err != nil {
		panic(fmt.Sprintf("registry.PathFor called with invalid name: %v", err))
	}
	return filepath.Join(Root(), name, "state.json")
}

func DataDirFor(name string) string {
	if err := ValidateName(name); err != nil {
		panic(fmt.Sprintf("registry.DataDirFor called with invalid name: %v", err))
	}
	return filepath.Join(Root(), name)
}

// Kept outside the data dir so Delete can RemoveAll the instance
// directory while Lock still holds the file open (Windows cannot unlink
// an open handle).
func LockPathFor(name string) string {
	if err := ValidateName(name); err != nil {
		panic(fmt.Sprintf("registry.LockPathFor called with invalid name: %v", err))
	}
	return filepath.Join(Root(), ".locks", name+".lock")
}

func NewState(name, spliceVersion string) *State {
	return &State{
		SchemaVersion: SchemaVersion,
		Name:          name,
		SpliceVersion: spliceVersion,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		Status:        StatusCreating,
		Ports:         map[string]int{},
		Credentials:   map[string]Credential{},
		Parties:       map[string]PartyRef{},
	}
}

func LookupByComposeProject(project string) (*State, error) {
	idx, err := ReadIndex()
	if err != nil {
		return nil, err
	}
	for _, e := range idx.Entries {
		s, err := Read(e.Name)
		if err != nil {
			continue
		}
		if s.ComposeProject == project {
			return s, nil
		}
	}
	return nil, ErrNotFound
}

func Read(name string) (*State, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	path := PathFor(name)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if s.SchemaVersion == 0 {
		return nil, fmt.Errorf("%s: missing schema_version", path)
	}
	if s.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("%s: schema_version %d newer than this DevKit's %d — %w",
			path, s.SchemaVersion, SchemaVersion, ErrNewerSchema)
	}
	if s.SchemaVersion < SchemaVersion {
		return migrateV1(&s), nil
	}
	return &s, nil
}

func ReadWithDataDir(name string) (*State, error) {
	s, err := Read(name)
	if err != nil {
		return nil, err
	}
	s.DataDir = DataDirFor(name)
	return s, nil
}

func Write(s *State) error {
	if err := ValidateName(s.Name); err != nil {
		return err
	}
	if s.SchemaVersion > SchemaVersion {
		return fmt.Errorf("state for %q has schema_version %d, newer than this DevKit's %d", s.Name, s.SchemaVersion, SchemaVersion)
	}
	s.SchemaVersion = SchemaVersion
	ensureV2(s)
	dir := DataDirFor(s.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create instance dir %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}

	path := filepath.Join(dir, "state.json")
	if err := backupV1(dir, path); err != nil {
		return err
	}
	if err := atomicWrite(path, data, 0o600); err != nil {
		return err
	}

	if err := indexAdd(s); err != nil {
		return fmt.Errorf("update index: %w", err)
	}
	return nil
}

func Delete(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := DataDirFor(name)
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}
	if err := indexRemove(name); err != nil {
		return fmt.Errorf("index remove: %w", err)
	}
	return nil
}

var forceFailBeforeRename func()

// Without the data fsync, a power loss shortly after the rename can
// persist the directory entry before the file's data blocks (on ext4 and
// other journaled filesystems without strict ordering), leaving a
// truncated state.json — exactly the corruption the temp+rename dance
// exists to prevent. The dir fsync makes the rename itself durable.
func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-state-*")
	if err != nil {
		return fmt.Errorf("create temp in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if forceFailBeforeRename != nil {
		forceFailBeforeRename()
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %s → %s: %w", tmpPath, path, err)
	}
	committed = true
	if err := fsyncDir(dir); err != nil {
		return fmt.Errorf("sync dir %s: %w", dir, err)
	}
	return nil
}
