package localnet

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology/render"
)

const (
	BuiltinTopologySource = "builtin:"
	TopologyInputFile     = "localnet.yaml"
	TopologyPlanFile      = "plan.json"
	savedPlanSchema       = 1
)

type TopologyInput struct {
	YAML    []byte
	Source  string
	Dirs    []string
	Project topology.DamlProject
}

type savedPlan struct {
	SchemaVersion int                 `json:"schema_version"`
	DevKitVersion string              `json:"devkit_version"`
	Plan          *types.TopologyPlan `json:"plan"`
}

type topologyRun struct {
	in      *TopologyInput
	file    *topology.File
	version string
	plan    *types.TopologyPlan
	changes *types.TopologyChanges
	output  *render.Output
}

func TopologyDir(name string) string {
	return filepath.Join(registry.DataDirFor(name), render.DirName)
}

func (in *TopologyInput) label() string {
	return cmp.Or(in.Source, "the topology")
}

func savedTopologyInput(name string, existing *registry.State) (*TopologyInput, error) {
	if existing == nil || existing.Topology == nil || existing.Topology.Digest == "" {
		return nil, nil
	}
	path := filepath.Join(TopologyDir(name), TopologyInputFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("instance %s was created from a topology, but its copy cannot be read (%w); pass the topology again", name, err)
	}
	return &TopologyInput{YAML: data, Source: existing.Topology.Source, Dirs: existing.Topology.Dirs, Project: savedProject(existing)}, nil
}

func savedProject(existing *registry.State) topology.DamlProject {
	if existing == nil || existing.Topology == nil {
		return topology.DamlProject{}
	}
	return topology.DamlProject{Dir: existing.Topology.DamlProject, Default: existing.Topology.DamlProjectDefault}
}

func formatIssue(source string, i topology.Issue) string {
	loc := source
	if i.Line > 0 {
		loc += ":" + strconv.Itoa(i.Line) + ":" + strconv.Itoa(i.Column)
	}
	msg := i.Message
	if i.Path != "" {
		msg = i.Path + ": " + msg
	}
	return loc + ": " + string(i.Severity) + ": " + msg
}

func pinSpliceVersion(f *topology.File, requested string, existing *registry.State) error {
	switch {
	case requested != "" && f.SpliceVersion != "" && requested != f.SpliceVersion:
		return fmt.Errorf("the topology sets spliceVersion %s, but Splice %s was requested; drop one of them", f.SpliceVersion, requested)
	case f.SpliceVersion != "":
	case requested != "":
		f.SpliceVersion = requested
	case existing != nil:
		f.SpliceVersion = existing.SpliceVersion
	}
	return nil
}

func topologyConflicts(opts *UpOptions) error {
	if opts.PortBase != 0 {
		return errors.New("a topology sets its ports with basePort; drop the port base from the request")
	}
	if IsMultiSync(opts.Profiles) {
		return fmt.Errorf("a topology declares its synchronizers; list app-synchronizer under dedicatedSynchronizers instead of enabling the %s profile", MultiSyncProfileName)
	}
	return nil
}

func loadTopology(prog Progress, opts *UpOptions, existing *registry.State) (*topologyRun, int) {
	in := opts.Topology
	if in == nil {
		saved, err := savedTopologyInput(opts.Name, existing)
		if err != nil {
			prog.StartStep(StepLoadTopology, "")
			prog.FailStep(StepLoadTopology, "Cannot replay the instance topology", err)
			return nil, ExitUserError
		}
		if saved == nil {
			return nil, ExitSuccess
		}
		in = saved
	}
	prog.StartStep(StepLoadTopology, in.Source)
	if err := topologyConflicts(opts); err != nil {
		prog.FailStep(StepLoadTopology, "Invalid up request", err)
		return nil, ExitUserError
	}
	in.Project = topology.ProjectFor(in.Project, savedProject(existing))
	f, issues := topology.Parse(in.YAML)
	if f != nil && !topology.HasErrors(issues) {
		f.UseProject(in.Project)
		if err := pinSpliceVersion(f, opts.Version, existing); err != nil {
			prog.FailStep(StepLoadTopology, "Conflicting Splice versions", err)
			return nil, ExitUserError
		}
		issues = topology.SortIssues(append(issues, topology.Validate(f, topology.ValidateEnv{Dirs: in.Dirs})...))
		if f.Name != "" && f.Name != opts.Name {
			prog.Warn(fmt.Sprintf("%s names instance %s; starting it as %s", in.label(), f.Name, opts.Name))
		}
	}
	if failed := reportIssues(prog, in, issues); failed != nil {
		prog.FailStep(StepLoadTopology, fmt.Sprintf("%s is not valid", in.label()), failed)
		return nil, ExitUserError
	}
	if f.Remote != nil {
		switch {
		case opts.IgnoreRemote:
			prog.Warn(fmt.Sprintf("ignoring the remote block for %s: starting the topology on this machine (--ignore-remote)", f.Remote.Host))
		case !runsHere(opts.Name, existing):
			prog.FailStep(StepLoadTopology, fmt.Sprintf("%s targets a remote host", in.label()), WithCode(errors.New(topology.RemoteUnsupported(f.Remote)), ErrCodeRemoteTopology))
			return nil, ExitUserError
		}
	}
	version, _ := topology.DefaultSpliceVersion()
	run := &topologyRun{in: in, file: f, version: cmp.Or(f.SpliceVersion, version)}
	prog.FinishStep(StepLoadTopology, "splice "+run.version)
	return run, ExitSuccess
}

func runsHere(name string, existing *registry.State) bool {
	saved, err := savedTopologyInput(name, existing)
	if err != nil || saved == nil {
		return false
	}
	f, _ := topology.Parse(saved.YAML)
	return f != nil && f.Remote != nil
}

func reportIssues(prog Progress, in *TopologyInput, issues []topology.Issue) error {
	var errs []string
	for _, i := range issues {
		line := formatIssue(in.label(), i)
		if i.Severity == topology.SeverityError {
			errs = append(errs, line)
			continue
		}
		prog.Warn(line)
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(strings.Join(errs, "\n"))
}

func (r *topologyRun) versionRequest(opts *UpOptions, existing *registry.State) versionRequest {
	req := versionRequest{tag: r.version, allowUncurated: opts.AllowUncurated}
	if existing != nil && existing.SpliceVersion == r.version {
		req.allowUncurated = true
	}
	return req
}

func readSavedPlan(name string) (*types.TopologyPlan, error) {
	data, err := os.ReadFile(filepath.Join(TopologyDir(name), TopologyPlanFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var saved savedPlan
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("read %s: %w", TopologyPlanFile, err)
	}
	if saved.SchemaVersion != savedPlanSchema || saved.Plan == nil {
		return nil, fmt.Errorf("%s has schema version %d; this DevKit reads version %d", TopologyPlanFile, saved.SchemaVersion, savedPlanSchema)
	}
	return saved.Plan, nil
}

var ErrLostBaseline = errors.New("its saved topology plan is missing")

func baseline(name string, existing *registry.State) (*types.TopologyPlan, string, error) {
	saved, err := readSavedPlan(name)
	switch {
	case err != nil:
		return nil, "", err
	case saved != nil:
		return saved, topology.BasisSaved, nil
	case existing == nil:
		return nil, "", nil
	case existing.Topology != nil && existing.Topology.Applied != "":
		return nil, "", fmt.Errorf("instance %s was created from a topology, but %w (%s), so DevKit cannot tell what a changed file would change; restore the instance from a snapshot, or remove it with `localnet remove %s` and create it again", name, ErrLostBaseline, filepath.Join(TopologyDir(name), TopologyPlanFile), name)
	case existing.Topology != nil && existing.Topology.Digest != "":
		return nil, "", nil
	default:
		return topology.ImplicitPlan(existing), topology.BasisInferred, nil
	}
}

func topologyBaseline(name string) (topology.Baseline, error) {
	existing, err := registry.Read(name)
	if errors.Is(err, registry.ErrNotFound) {
		return topology.Baseline{}, nil
	}
	if err != nil {
		return topology.Baseline{}, fmt.Errorf("its state cannot be read: %w", err)
	}
	plan, basis, err := baseline(name, existing)
	if err != nil {
		return topology.Baseline{}, err
	}
	return topology.Baseline{Plan: plan, Basis: basis, SpliceVersion: existing.SpliceVersion, RunsHere: runsHere(name, existing), Project: savedProject(existing)}, nil
}

func TopologyPlanReport(data []byte, instance string, dirs []string, project topology.DamlProject) types.TopologyPlanResponse {
	return topology.PlanReport(data, topology.PlanOptions{Instance: instance, Dirs: dirs, Project: project, Baseline: topologyBaseline})
}

func TopologyName(data []byte) string {
	f, _ := topology.Parse(data)
	if f == nil || registry.ValidateName(f.Name) != nil {
		return ""
	}
	return f.Name
}

func topologyFlags(opts *UpOptions, run *topologyRun) error {
	switch {
	case opts.ApplyRestart && opts.Recreate:
		return errors.New("--apply-restart and --recreate exclude each other: --recreate already starts the instance from scratch")
	case run == nil && (opts.ApplyRestart || opts.Recreate):
		return errors.New("--apply-restart and --recreate apply a topology; pass the file with --topology")
	}
	return nil
}

func refuseChanges(opts *UpOptions, c types.TopologyChanges) error {
	var why string
	switch {
	case c.Class == topology.ChangeNone, opts.Recreate:
		return nil
	case c.Basis == topology.BasisInferred && opts.ApplyRestart && c.Class != topology.ChangeRecreate:
		return nil
	case c.Basis == topology.BasisInferred:
		why = fmt.Sprintf("instance %s was not created from a topology, so up changes it only with --apply-restart or --recreate", opts.Name)
	case c.Class == topology.ChangeProvision:
		return nil
	case c.Class == topology.ChangeRestart && opts.ApplyRestart:
		return nil
	case c.Class == topology.ChangeRestart:
		why = "these changes recreate the instance's containers, so up applies them only with --apply-restart, which keeps the ledger data"
	default:
		why = "these changes need a new instance, so up applies them only with --recreate, which deletes the ledger data"
	}
	lines := append([]string{why + ":"}, changeLines(c)...)
	lines = append(lines, fmt.Sprintf("Or remove the instance with `localnet remove %s`, then create it again from the topology.", opts.Name))
	return errors.New(strings.Join(lines, "\n"))
}

func changeLines(c types.TopologyChanges) []string {
	var lines []string
	for _, it := range c.Items {
		if it.Class != topology.ChangeNone {
			lines = append(lines, "  "+it.Class+"  "+it.Path+": "+it.Reason)
		}
	}
	return lines
}

func (r *topologyRun) planFor(prog Progress, opts *UpOptions, existing *registry.State) int {
	name := opts.Name
	prog.StartStep(StepPlan, "")
	prior, basis, err := baseline(name, existing)
	if errors.Is(err, ErrLostBaseline) && opts.Recreate {
		prior, err = nil, nil
	}
	if errors.Is(err, ErrLostBaseline) {
		prog.FailStep(StepPlan, "The topology changes cannot be checked", err)
		return ExitUserError
	}
	if err != nil {
		prog.FailStep(StepPlan, "Cannot read the saved topology plan", err)
		return ExitRuntimeFailure
	}
	plan, issues := topology.NewPlan(r.file, topology.PlanInput{Instance: name, Dirs: r.in.Dirs, Prior: prior})
	if failed := reportIssues(prog, r.in, issues); failed != nil {
		prog.FailStep(StepPlan, fmt.Sprintf("%s cannot be planned", r.in.label()), failed)
		return ExitUserError
	}
	r.plan = plan
	if prior != nil {
		changes := topology.Diff(name, basis, prior, plan)
		r.changes = &changes
		if err := refuseChanges(opts, changes); err != nil {
			prog.FailStep(StepPlan, "The topology changes cannot be applied", err)
			return ExitUserError
		}
	}
	prog.FinishStep(StepPlan, r.planDetail())
	return ExitSuccess
}

func (r *topologyRun) memory() types.TopologyMemory {
	if r == nil {
		return types.TopologyMemory{}
	}
	return r.plan.Memory
}

func (r *topologyRun) planDetail() string {
	m := r.plan.Memory
	detail := fmt.Sprintf("%d generated validators · %d dedicated synchronizers", m.GeneratedValidators, m.DedicatedSynchronizers)
	if r.changes != nil {
		detail += " · changes: " + r.changes.Class
	}
	return detail
}

func readUpstream(projectDir string, parts ...string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(append([]string{projectDir}, parts...)...))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (r *topologyRun) materialize(dataDir, projectDir string) error {
	alpha, err := readUpstream(projectDir, "env", render.AlphaEnv)
	if err != nil {
		return err
	}
	resources, err := readUpstream(projectDir, "resource-constraints.yaml")
	if err != nil {
		return err
	}
	out, err := render.Materialize(render.Input{Plan: r.plan, DataDir: dataDir, Upstream: render.Upstream{AlphaEnv: alpha, Resources: resources}})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out.Dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", out.Dir, err)
	}
	if err := os.WriteFile(filepath.Join(out.Dir, TopologyInputFile), r.in.YAML, 0o644); err != nil {
		return fmt.Errorf("copy the topology input: %w", err)
	}
	r.output = out
	return nil
}

func (r *topologyRun) profiles(optIns []string) []string {
	return append(slices.Clone(r.output.Profiles), optIns...)
}

func defaultParticipant(plan *types.TopologyPlan) string {
	for _, n := range plan.Nodes {
		if n.Name == registry.DefaultParticipant {
			return n.Name
		}
	}
	for _, n := range plan.Nodes {
		if n.Kind == topology.NodeKindValidator {
			return n.Name
		}
	}
	return topology.SVName
}

func (r *topologyRun) registryTopology(profiles []string) *registry.Topology {
	profile := registry.TopologyProfileCustom
	if name, ok := strings.CutPrefix(r.in.Source, BuiltinTopologySource); ok {
		profile = name
	}
	t := &registry.Topology{
		Profile:            profile,
		Participants:       render.Participants(r.plan),
		DefaultParticipant: defaultParticipant(r.plan),
		Source:             r.in.Source,
		Dirs:               r.in.Dirs,
		DamlProject:        r.in.Project.Dir,
		DamlProjectDefault: r.in.Project.Default,
		Digest:             r.plan.Digest,
	}
	for _, s := range r.plan.Synchronizers {
		kind := registry.SynchronizerKindDedicated
		if s.Name == topology.GlobalSynchronizer {
			kind = registry.SynchronizerKindGlobal
		}
		t.Synchronizers = append(t.Synchronizers, registry.Synchronizer{Alias: s.Alias, Kind: kind})
	}
	t.Fingerprint = registry.TopologyFingerprint(r.plan.SpliceVersion, profiles, t)
	return t
}

func (r *topologyRun) saveBaseline() error {
	data, err := json.MarshalIndent(savedPlan{SchemaVersion: savedPlanSchema, DevKitVersion: buildinfo.Version(), Plan: r.plan}, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(r.output.Dir, TopologyPlanFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func hostPortConflicts(ps []registry.Participant) error {
	var busy []string
	for _, p := range ps {
		for _, api := range []string{registry.PortLedger, registry.PortAdmin, registry.PortValidatorAdmin, registry.PortJSON} {
			if port := p.HostPorts[api]; port > 0 && !portIsFree(port) {
				busy = append(busy, fmt.Sprintf("%s %s=%d", p.Name, api, port))
			}
		}
	}
	if len(busy) > 0 {
		return &PortBaseConflict{Busy: busy}
	}
	return nil
}
