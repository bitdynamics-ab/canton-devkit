package localnetconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	DirName         = "localnetconfig"
	InputFile       = "localnet.yaml"
	PlanFile        = "plan.json"
	ProvisionFile   = "provision.json"
	VerifyFile      = "verify.json"
	savedPlanSchema = 1
)

type savedPlan struct {
	SchemaVersion int                         `json:"schema_version"`
	DevKitVersion string                      `json:"devkit_version"`
	Plan          *types.LocalNetConfigPlan   `json:"plan"`
	Provisioned   []string                    `json:"provisioned,omitempty"`
	DARs          map[string][]ProvisionedDAR `json:"dars,omitempty"`
	Unfinished    []*types.LocalNetConfigPlan `json:"unfinished,omitempty"`
}

var (
	ErrLostBaseline = errors.New("its saved plan is missing")
	ErrNotFromFile  = errors.New("the instance was not created from a LocalNet config")
	ErrNotApplied   = errors.New("no up has finished with the LocalNet config of the instance yet")
	ErrNoImplicit   = errors.New("no LocalNet config can describe the instance")
)

func FromFile(s *registry.State) bool {
	return s != nil && s.Topology != nil && s.Topology.Digest != ""
}

func Unapplied(s *registry.State) bool {
	return FromFile(s) && (s.Topology.Applied == "" || s.Topology.ApplyPending)
}

func SavedInput(s *registry.State) (*Input, error) {
	if !FromFile(s) {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(s.DataDir, DirName, InputFile))
	if err != nil {
		return nil, fmt.Errorf("instance %s was created from a LocalNet config, but its copy cannot be read (%w); pass the file again with --file", s.Name, err)
	}
	in := &Input{YAML: data, Source: s.Topology.Source, Dirs: s.Topology.Dirs, Project: SavedProject(s)}
	if provisioned, err := ProvisionedPackages(s); err == nil {
		in.Provisioned = provisioned
	}
	return in, nil
}

func SavedProject(s *registry.State) DamlProject {
	if s == nil || s.Topology == nil {
		return DamlProject{}
	}
	return DamlProject{Dir: s.Topology.DamlProject, Default: s.Topology.DamlProjectDefault}
}

func RunsHere(s *registry.State) bool {
	saved, err := SavedInput(s)
	if err != nil || saved == nil {
		return false
	}
	f, _ := Parse(saved.YAML)
	return f != nil && f.Remote != nil
}

func EncodeSavedPlan(plan *types.LocalNetConfigPlan, provisioned []string, dars map[string][]ProvisionedDAR) ([]byte, error) {
	return encodeSavedPlan(&savedPlan{SchemaVersion: savedPlanSchema, DevKitVersion: buildinfo.Version(), Plan: plan, Provisioned: provisioned, DARs: dars})
}

func encodeSavedPlan(saved *savedPlan) ([]byte, error) {
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func UnfinishedPlans(s *registry.State) ([]*types.LocalNetConfigPlan, error) {
	saved, err := readSavedPlan(s)
	if saved == nil || err != nil {
		return nil, err
	}
	return saved.Unfinished, nil
}

func EncodeUnfinished(s *registry.State, plan *types.LocalNetConfigPlan) ([]byte, error) {
	saved, err := readSavedPlan(s)
	if err != nil || !FromFile(s) {
		return nil, err
	}
	if saved == nil {
		saved = &savedPlan{SchemaVersion: savedPlanSchema, DevKitVersion: buildinfo.Version()}
	}
	for _, known := range append([]*types.LocalNetConfigPlan{saved.Plan}, saved.Unfinished...) {
		if known != nil && known.Digest == plan.Digest {
			return nil, nil
		}
	}
	saved.Unfinished = append(saved.Unfinished, plan)
	return encodeSavedPlan(saved)
}

func EncodeProvisionedDARs(s *registry.State, dars map[string][]ProvisionedDAR) ([]byte, error) {
	saved, err := readSavedPlan(s)
	if saved == nil || err != nil {
		return nil, err
	}
	if saved.DARs == nil {
		saved.DARs = map[string][]ProvisionedDAR{}
	}
	maps.Copy(saved.DARs, dars)
	return encodeSavedPlan(saved)
}

func ParseSavedPlan(data []byte) (*types.LocalNetConfigPlan, error) {
	saved, err := parseSavedPlan(data)
	if err != nil {
		return nil, err
	}
	if saved.Plan == nil {
		return nil, fmt.Errorf("%s holds no plan that an up finished", PlanFile)
	}
	return saved.Plan, nil
}

func parseSavedPlan(data []byte) (*savedPlan, error) {
	var saved savedPlan
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("read %s: %w", PlanFile, err)
	}
	if saved.SchemaVersion != savedPlanSchema || saved.Plan == nil && len(saved.Unfinished) == 0 {
		return nil, fmt.Errorf("%s has schema version %d; this DevKit reads version %d", PlanFile, saved.SchemaVersion, savedPlanSchema)
	}
	return &saved, nil
}

func SavedPlan(s *registry.State) (*types.LocalNetConfigPlan, error) {
	saved, err := readSavedPlan(s)
	if saved == nil || err != nil {
		return nil, err
	}
	return saved.Plan, nil
}

func readSavedPlan(s *registry.State) (*savedPlan, error) {
	if !FromFile(s) {
		return nil, nil
	}
	path := planPath(s)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unreadablePlan(s, err)
	}
	saved, err := parseSavedPlan(data)
	if err != nil {
		return nil, unreadablePlan(s, fmt.Errorf("%s: %w", path, err))
	}
	return saved, nil
}

func planPath(s *registry.State) string {
	return filepath.Join(s.DataDir, DirName, PlanFile)
}

func unreadablePlan(s *registry.State, err error) error {
	return fmt.Errorf("the saved plan of instance %s cannot be read (%w); use the DevKit version that saved it, or start over with `localnet up %s --recreate`, which deletes its ledger data", s.Name, err, s.Name)
}

func PlanOf(s *registry.State) (*types.LocalNetConfigPlan, string, error) {
	if s == nil {
		return nil, "", nil
	}
	if !FromFile(s) {
		return ImplicitPlan(s), BasisInferred, nil
	}
	saved, err := SavedPlan(s)
	switch {
	case err != nil:
		return nil, "", err
	case saved != nil:
		return saved, BasisSaved, nil
	case s.Topology.Applied != "":
		return nil, "", fmt.Errorf("instance %s was created from a LocalNet config, but %w (%s), so DevKit cannot tell what a changed file would change; start over with `localnet up %s --recreate`, which deletes its ledger data", s.Name, ErrLostBaseline, planPath(s), s.Name)
	default:
		return nil, "", nil
	}
}

func DeclaredPlan(s *registry.State) (*types.LocalNetConfigPlan, error) {
	if !FromFile(s) {
		return nil, ErrNotFromFile
	}
	plan, _, err := PlanOf(s)
	if err == nil && plan == nil {
		err = ErrNotApplied
	}
	return plan, err
}

func LastVerify(s *registry.State) (*types.CheckReport, error) {
	data, err := os.ReadFile(filepath.Join(s.DataDir, DirName, VerifyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r types.CheckReport
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("read %s: %w", VerifyFile, err)
	}
	return &r, nil
}

func InstanceBaseline(name string) (Baseline, error) {
	existing, err := registry.ReadWithDataDir(name)
	if errors.Is(err, registry.ErrNotFound) {
		return Baseline{}, nil
	}
	if err != nil {
		return Baseline{}, fmt.Errorf("its state cannot be read: %w", err)
	}
	base := Baseline{SpliceVersion: existing.SpliceVersion, RunsHere: RunsHere(existing), Project: SavedProject(existing)}
	if existing.RemovalPending {
		return base, fmt.Errorf("the last `localnet up %s --recreate` did not finish; the next up finishes it, which deletes the ledger data", name)
	}
	if base.Plan, base.Basis, err = PlanOf(existing); err != nil {
		return Baseline{}, err
	}
	if base.Unfinished, err = UnfinishedPlans(existing); err != nil {
		return Baseline{}, err
	}
	return base, nil
}
