package localnetconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	DirName         = "localnetconfig"
	inputFile       = "localnet.yaml"
	planFile        = "plan.json"
	savedPlanSchema = 1
)

type savedPlan struct {
	SchemaVersion int                       `json:"schema_version"`
	DevKitVersion string                    `json:"devkit_version"`
	Plan          *types.LocalNetConfigPlan `json:"plan"`
}

func FromFile(s *registry.State) bool {
	return s != nil && s.Topology != nil && s.Topology.ConfigDigest != ""
}

func Save(dataDir string, in *Input, plan *types.LocalNetConfigPlan) error {
	dir := filepath.Join(dataDir, DirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(savedPlan{SchemaVersion: savedPlanSchema, DevKitVersion: buildinfo.Version(), Plan: plan}, "", "  ")
	if err != nil {
		return err
	}
	if err := replaceFile(filepath.Join(dir, inputFile), in.YAML); err != nil {
		return err
	}
	return replaceFile(filepath.Join(dir, planFile), append(data, '\n'))
}

func replaceFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func SavedInput(s *registry.State) (*Input, error) {
	if !FromFile(s) {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(s.DataDir, DirName, inputFile))
	if err != nil {
		return nil, fmt.Errorf("instance %s was created from a LocalNet config file, but its copy cannot be read (%w); pass the file again with --file", s.Name, err)
	}
	return &Input{YAML: data, Source: s.Topology.ConfigSource, Builtin: s.Topology.ConfigBuiltin, Dirs: s.Topology.ConfigDirs, Project: savedProject(s)}, nil
}

func savedProject(s *registry.State) DamlProject {
	if s == nil || s.Topology == nil {
		return DamlProject{}
	}
	return DamlProject{Dir: s.Topology.DamlProject, Default: s.Topology.DamlProjectDefault}
}

func readSavedPlan(s *registry.State) (*types.LocalNetConfigPlan, error) {
	path := filepath.Join(s.DataDir, DirName, planFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var saved savedPlan
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if saved.SchemaVersion != savedPlanSchema {
		return nil, fmt.Errorf("%s has schema version %d, and this DevKit reads version %d", path, saved.SchemaVersion, savedPlanSchema)
	}
	if saved.Plan == nil {
		return nil, fmt.Errorf("%s holds no plan", path)
	}
	return saved.Plan, nil
}

var ErrNotFromFile = errors.New("it was not started from a LocalNet config file")

func PlanOf(s *registry.State) (*types.LocalNetConfigPlan, error) {
	if !FromFile(s) {
		return nil, ErrNotFromFile
	}
	return readSavedPlan(s)
}

func NeverStarted(s *registry.State) bool {
	return FromFile(s) && !s.Topology.ConfigStarted
}

func BaselineOf(s *registry.State) (Baseline, error) {
	if s == nil {
		return Baseline{}, nil
	}
	if !FromFile(s) {
		return Baseline{Plan: ImplicitPlan(s), Basis: BasisInferred, SpliceVersion: s.SpliceVersion}, nil
	}
	if NeverStarted(s) {
		return Baseline{SpliceVersion: s.SpliceVersion, Project: savedProject(s)}, nil
	}
	plan, err := readSavedPlan(s)
	if err != nil {
		return Baseline{}, fmt.Errorf("the plan that instance %s was started with cannot be read, so DevKit cannot tell what the file would change: %w", s.Name, err)
	}
	return Baseline{Plan: plan, Basis: BasisSaved, SpliceVersion: s.SpliceVersion, Project: savedProject(s)}, nil
}

func InstanceBaseline(name string) (Baseline, error) {
	existing, err := registry.Read(name)
	if errors.Is(err, registry.ErrNotFound) {
		return Baseline{}, nil
	}
	if err != nil {
		return Baseline{}, fmt.Errorf("its state cannot be read: %w", err)
	}
	return BaselineOf(existing)
}
