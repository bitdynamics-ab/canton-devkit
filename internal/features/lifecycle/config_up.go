package lifecycle

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type configRun struct {
	in      *localnetconfig.Input
	file    *localnetconfig.File
	version string
	plan    *types.LocalNetConfigPlan
	changes *types.LocalNetConfigChanges
	output  *render.Output

	provisioned []string
	dars        map[string][]localnetconfig.ProvisionedDAR
	keep        []string
}

func priorState(name string) (*registry.State, error) {
	state, err := registry.Read(name)
	if err != nil {
		return nil, err
	}
	state.DataDir = registry.DataDirFor(name)
	return state, nil
}

func (o *UpOptions) command() string {
	command := "localnet up " + o.Name
	if o.Config != nil && o.Config.Source != "" {
		command += " --file " + shellArgument(runtime.GOOS, strings.TrimPrefix(o.Config.Source, localnetconfig.BuiltinSource))
	}
	if o.IgnoreRemote {
		command += " --ignore-remote"
	}
	if o.SkipProvision {
		command += " --skip-provision"
	}
	if o.SkipVerify {
		command += " --skip-verify"
	}
	return command
}

func shellArgument(goos, path string) string {
	safe := "_@%+=:,./-"
	if goos == "windows" {
		safe += `\~`
	}
	needsQuotes := strings.ContainsFunc(path, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(safe, r)
	})
	switch {
	case !needsQuotes:
		return path
	case goos == "windows":
		return `"` + path + `"`
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func loadConfig(prog progress.Progress, opts *UpOptions, existing *registry.State) (*configRun, int) {
	in := opts.Config
	if in == nil {
		saved, err := localnetconfig.SavedInput(existing)
		if err != nil {
			prog.StartStep(progress.StepLoadConfig, "")
			prog.FailStep(progress.StepLoadConfig, "Cannot replay the LocalNet config of the instance", err)
			return nil, exitcode.ExitUserError
		}
		if saved == nil {
			return nil, exitcode.ExitSuccess
		}
		in = saved
	}
	prog.StartStep(progress.StepLoadConfig, in.Source)
	if err := configConflicts(opts); err != nil {
		prog.FailStep(progress.StepLoadConfig, "Invalid up request", err)
		return nil, exitcode.ExitUserError
	}
	f, issues, err := parseConfig(in, opts.Version, existing)
	if err != nil {
		prog.FailStep(progress.StepLoadConfig, "Conflicting Splice versions", err)
		return nil, exitcode.ExitUserError
	}
	if f != nil && !localnetconfig.HasErrors(issues) && f.Name != "" && f.Name != opts.Name {
		prog.Warn(fmt.Sprintf("%s names instance %s; starting it as %s", in.Label(), f.Name, opts.Name))
	}
	if failed := reportIssues(prog, in, issues); failed != nil {
		prog.FailStep(progress.StepLoadConfig, fmt.Sprintf("%s is not valid", in.Label()), failed)
		return nil, exitcode.ExitUserError
	}
	if f.Remote != nil {
		switch {
		case opts.IgnoreRemote:
			prog.Warn(fmt.Sprintf("ignoring the remote block for %s: starting the LocalNet on this machine (--ignore-remote)", f.Remote.Host))
		case !localnetconfig.RunsHere(existing):
			prog.FailStep(progress.StepLoadConfig, fmt.Sprintf("%s targets a remote host", in.Label()), progress.WithCode(
				fmt.Errorf("%s runs on this machine, and the remote block names %s@%s; pass --ignore-remote to use the file here", opts.Name, f.Remote.User, f.Remote.Host),
				ErrCodeRemoteConfig))
			return nil, exitcode.ExitUserError
		}
	}
	version, _ := localnetconfig.DefaultSpliceVersion()
	run := &configRun{in: in, file: f, version: cmp.Or(f.SpliceVersion, version)}
	prog.FinishStep(progress.StepLoadConfig, "splice "+run.version)
	return run, exitcode.ExitSuccess
}

func configConflicts(opts *UpOptions) error {
	if opts.PortBase != 0 {
		return errors.New("a LocalNet config sets its ports with basePort; drop the port base from the request")
	}
	if opts.Config != nil && len(opts.Config.Dirs) == 0 {
		if path := relativePackagePath(opts.Config.YAML); path != "" {
			return fmt.Errorf("packages: %s is relative, and the request names no folder that it starts from; send the folder of the file as config_base_dir, or use an absolute path", path)
		}
	}
	return nil
}

func relativePackagePath(yaml []byte) string {
	f, _ := localnetconfig.Parse(yaml)
	if f == nil {
		return ""
	}
	for _, pkg := range f.Packages.List {
		if path := cmp.Or(pkg.DAR, pkg.Project); path != "" && !filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}

func parseConfig(in *localnetconfig.Input, version string, existing *registry.State) (*localnetconfig.File, []localnetconfig.Issue, error) {
	in.Project = localnetconfig.ProjectFor(in.Project, localnetconfig.SavedProject(existing))
	f, issues := localnetconfig.Parse(in.YAML)
	if f == nil || localnetconfig.HasErrors(issues) {
		return f, issues, nil
	}
	f.UseProject(in.Project)
	if err := pinSpliceVersion(f, version, existing); err != nil {
		return nil, nil, err
	}
	return f, localnetconfig.SortIssues(append(issues, localnetconfig.Validate(f, localnetconfig.ValidateEnv{Dirs: in.Dirs, Provisioned: in.Provisioned})...)), nil
}

func pinSpliceVersion(f *localnetconfig.File, requested string, existing *registry.State) error {
	switch {
	case requested != "" && f.SpliceVersion != "" && requested != f.SpliceVersion:
		return fmt.Errorf("the LocalNet config sets spliceVersion %s, but Splice %s was requested; drop one of them", f.SpliceVersion, requested)
	case f.SpliceVersion != "":
	case requested != "":
		f.SpliceVersion = requested
	case existing != nil:
		f.SpliceVersion = existing.SpliceVersion
	}
	return nil
}

func reportIssues(prog progress.Progress, in *localnetconfig.Input, issues []localnetconfig.Issue) error {
	var errs []string
	for _, i := range issues {
		line := formatIssue(in.Label(), i)
		if i.Severity == localnetconfig.SeverityError {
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

func formatIssue(source string, i localnetconfig.Issue) string {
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

func notUpWithConfig(name string) string {
	return fmt.Sprintf("the last up of %q with its LocalNet config did not finish", name)
}

func configNeeds(opts *UpOptions) (version string, memory types.LocalNetConfigMemory) {
	if opts.Config == nil {
		return opts.Version, memory
	}
	f, issues, err := parseConfig(opts.Config, opts.Version, nil)
	if err != nil || localnetconfig.HasErrors(issues) {
		return opts.Version, memory
	}
	plan, _ := localnetconfig.NewPlan(f, localnetconfig.PlanInput{Instance: opts.Name, Dirs: opts.Config.Dirs})
	return plan.SpliceVersion, plan.Memory
}

func (r *configRun) versionRequest(opts *UpOptions, existing *registry.State) versionRequest {
	req := versionRequest{tag: r.version, allowUncurated: opts.AllowUncurated}
	if existing != nil && existing.SpliceVersion == r.version {
		req.allowUncurated = true
		req.reused = opts.Version == ""
	}
	return req
}

func (r *configRun) planFor(prog progress.Progress, name string, existing *registry.State) int {
	if r == nil {
		return exitcode.ExitSuccess
	}
	prog.StartStep(progress.StepPlan, "")
	prior, basis, err := localnetconfig.PlanOf(existing)
	if errors.Is(err, localnetconfig.ErrLostBaseline) {
		prog.FailStep(progress.StepPlan, "The changes of the LocalNet config cannot be checked", err)
		return exitcode.ExitUserError
	}
	if err != nil {
		prog.FailStep(progress.StepPlan, "Cannot read the saved plan of the instance", err)
		return exitcode.ExitRuntimeFailure
	}
	plan, issues := localnetconfig.NewPlan(r.file, localnetconfig.PlanInput{Instance: name, Dirs: r.in.Dirs, Prior: prior, Provisioned: r.in.Provisioned})
	if failed := reportIssues(prog, r.in, issues); failed != nil {
		prog.FailStep(progress.StepPlan, fmt.Sprintf("%s cannot be planned", r.in.Label()), failed)
		return exitcode.ExitUserError
	}
	r.plan = plan
	if err := r.trackPackages(existing, prior); err != nil {
		prog.FailStep(progress.StepPlan, "Cannot read the saved plan of the instance", err)
		return exitcode.ExitRuntimeFailure
	}
	if prior != nil {
		changes := localnetconfig.Diff(name, basis, prior, plan)
		r.changes = &changes
		if err := refuseChanges(name, changes); err != nil {
			prog.FailStep(progress.StepPlan, "The changes of the LocalNet config cannot be applied", err)
			return exitcode.ExitUserError
		}
	}
	prog.FinishStep(progress.StepPlan, r.planDetail())
	return exitcode.ExitSuccess
}

func (r *configRun) trackPackages(existing *registry.State, prior *types.LocalNetConfigPlan) error {
	provisioned, err := localnetconfig.ProvisionedPackages(existing)
	if err != nil || len(provisioned) == 0 {
		return err
	}
	recorded, err := localnetconfig.ProvisionedDARs(existing)
	if err != nil {
		return err
	}
	r.provisioned = localnetconfig.StillProvisioned(provisioned, prior, r.plan)
	r.dars = darsOf(recorded, r.provisioned)
	for _, p := range r.plan.Packages {
		if len(r.in.Provisioned) > 0 && slices.Contains(r.provisioned, p.Name) && localnetconfig.SourceGone(p) {
			r.keep = append(r.keep, p.Name)
		}
	}
	return nil
}

func darsOf(recorded map[string][]localnetconfig.ProvisionedDAR, packages []string) map[string][]localnetconfig.ProvisionedDAR {
	out := map[string][]localnetconfig.ProvisionedDAR{}
	for _, name := range packages {
		if dars, ok := recorded[name]; ok {
			out[name] = dars
		}
	}
	return out
}

func refuseChanges(name string, c types.LocalNetConfigChanges) error {
	var why string
	keep := "undo them in the file"
	switch {
	case c.Class == localnetconfig.ChangeNone:
		return nil
	case c.Basis == localnetconfig.BasisInferred:
		why = fmt.Sprintf("instance %s was not created from a LocalNet config, and up does not change it into another LocalNet", name)
		keep = "run up without --file"
	case c.Class == localnetconfig.ChangeProvision:
		return nil
	default:
		why = "up does not apply these changes to an instance that exists"
	}
	lines := append([]string{why + ":"}, changeLines(c)...)
	lines = append(lines, fmt.Sprintf("To keep the instance, %s. To apply them, remove the instance with `localnet remove %s`, which deletes its ledger data, then create it again from the file.", keep, name))
	return errors.New(strings.Join(lines, "\n"))
}

func changeLines(c types.LocalNetConfigChanges) []string {
	var lines []string
	for _, it := range c.Items {
		if it.Class != localnetconfig.ChangeNone {
			lines = append(lines, "  "+it.Class+"  "+it.Path+": "+it.Reason)
		}
	}
	return lines
}

func (r *configRun) memory() types.LocalNetConfigMemory {
	if r == nil {
		return types.LocalNetConfigMemory{}
	}
	return r.plan.Memory
}

func (r *configRun) planDetail() string {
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

func (r *configRun) materialize(dataDir, projectDir string) error {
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
	if err := os.WriteFile(filepath.Join(out.Dir, localnetconfig.InputFile), r.in.YAML, 0o644); err != nil {
		return fmt.Errorf("copy the LocalNet config: %w", err)
	}
	r.output = out
	if r.matchesPlainInstance() {
		return r.savePlan()
	}
	return nil
}

func (r *configRun) matchesPlainInstance() bool {
	return r.changes != nil && r.changes.Basis == localnetconfig.BasisInferred
}

func (r *configRun) profiles(optIns []string) []string {
	return append(slices.Clone(r.output.Profiles), optIns...)
}

func (r *configRun) registryTopology(profiles []string, prior *registry.State) *registry.Topology {
	profile := registry.TopologyProfileCustom
	if name, ok := strings.CutPrefix(r.in.Source, localnetconfig.BuiltinSource); ok {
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
		ApplyPending:       true,
	}
	switch {
	case r.matchesPlainInstance():
		t.Applied = r.plan.Digest
	case prior != nil && prior.Topology != nil:
		t.Applied = prior.Topology.Applied
	}
	for _, s := range r.plan.Synchronizers {
		kind := registry.SynchronizerKindDedicated
		if s.Name == localnetconfig.GlobalSynchronizer {
			kind = registry.SynchronizerKindGlobal
		}
		t.Synchronizers = append(t.Synchronizers, registry.Synchronizer{Alias: s.Alias, Kind: kind})
	}
	t.Fingerprint = registry.TopologyFingerprint(r.plan.SpliceVersion, profiles, t)
	return t
}

func defaultParticipant(plan *types.LocalNetConfigPlan) string {
	for _, n := range plan.Nodes {
		if n.Name == registry.DefaultParticipant {
			return n.Name
		}
	}
	for _, n := range plan.Nodes {
		if n.Kind == localnetconfig.NodeKindValidator {
			return n.Name
		}
	}
	return localnetconfig.SVName
}

func (r *configRun) markRunning(state *registry.State) error {
	if r != nil {
		if err := r.savePlan(); err != nil {
			return err
		}
		state.Topology.Applied = r.plan.Digest
		state.Topology.ApplyPending = false
	}
	state.Status = registry.StatusRunning
	return nil
}

func failSavedPlan(prog progress.Progress, step progress.Step, state *registry.State, err error) int {
	markFailed(state, prog.Err())
	prog.FailStep(step, "Could not save the plan of the LocalNet config",
		progress.WithCode(fmt.Errorf("%w; the services are up, but run up again so DevKit records what it applied", err), ErrCodeSaveConfig))
	return exitcode.ExitRuntimeFailure
}

func (r *configRun) savePlan() error {
	data, err := localnetconfig.EncodeSavedPlan(r.plan, r.provisioned, r.dars)
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(r.output.Dir, localnetconfig.PlanFile), data)
}

func replaceFile(path string, data []byte) error {
	return replaceFileVia(path+".tmp", path, data)
}

func replaceFileVia(tmp, path string, data []byte) error {
	err := os.WriteFile(tmp, data, 0o644)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func hostPortConflicts(ps []registry.Participant) error {
	var busy []string
	for _, f := range validatorHostPorts(ps) {
		if !portIsFree(f.port) {
			busy = append(busy, fmt.Sprintf("%s=%d", f.name, f.port))
		}
	}
	if len(busy) > 0 {
		return &PortBaseConflict{Busy: busy}
	}
	return nil
}
