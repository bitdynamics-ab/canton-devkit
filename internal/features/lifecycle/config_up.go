package lifecycle

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const multiSyncStartup = "multi-sync-startup"

type configRun struct {
	in       *localnetconfig.Input
	plan     *types.LocalNetConfigPlan
	warnings []string
	output   *render.Output
	dars     provision.DARs
}

func inputFor(opts *UpOptions, existing *registry.State) (*localnetconfig.Input, error) {
	if opts.Config != nil {
		return opts.Config, nil
	}
	return localnetconfig.SavedInput(existing)
}

func loadConfig(opts *UpOptions, existing *registry.State) (*configRun, error) {
	in, err := inputFor(opts, existing)
	if err != nil || in == nil {
		return nil, err
	}
	if opts.PortBase != 0 {
		return nil, errors.New("a LocalNet config file sets its ports with basePort, so it cannot be combined with --port-base")
	}
	base, err := localnetconfig.BaselineOf(existing)
	if err != nil {
		return nil, err
	}
	run := &configRun{in: in}
	f, issues := localnetconfig.Parse(in.YAML)
	if err := run.report(issues); err != nil {
		return nil, err
	}
	if f.Remote != nil {
		return nil, fmt.Errorf("%s: %s", in.Label(), localnetconfig.RemoteUnsupported(f.Remote))
	}
	if f.SpliceVersion != "" && opts.Version != "" && f.SpliceVersion != opts.Version {
		return nil, fmt.Errorf("%s sets spliceVersion %s, but Splice %s was requested; drop one of them", in.Label(), f.SpliceVersion, opts.Version)
	}
	f.SpliceVersion = cmp.Or(f.SpliceVersion, opts.Version, base.SpliceVersion)
	in.Project = localnetconfig.ProjectFor(in.Project, base.Project)
	f.UseProject(in.Project)
	if err := run.report(localnetconfig.Validate(f, localnetconfig.ValidateEnv{Dirs: in.Dirs})); err != nil {
		return nil, err
	}
	if f.Name != "" && f.Name != opts.Name {
		run.warnings = append(run.warnings, fmt.Sprintf("%s names the instance %s; using %s", in.Label(), f.Name, opts.Name))
	}
	plan, issues := localnetconfig.NewPlan(f, localnetconfig.PlanInput{Instance: opts.Name, Dirs: in.Dirs, Prior: base.Plan})
	if err := run.report(issues); err != nil {
		return nil, err
	}
	run.plan = plan
	if base.Plan != nil {
		if err := refuseChanges(opts.Name, localnetconfig.Diff(opts.Name, base.Basis, base.Plan, plan)); err != nil {
			return nil, err
		}
	}
	return run, nil
}

func (r *configRun) report(issues []localnetconfig.Issue) error {
	var errs []string
	for _, i := range issues {
		if i.Severity == localnetconfig.SeverityError {
			errs = append(errs, describeIssue(r.in.Label(), i))
			continue
		}
		r.warnings = append(r.warnings, describeIssue(r.in.Label(), i))
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(strings.Join(errs, "\n"))
}

func describeIssue(source string, i localnetconfig.Issue) string {
	loc := source
	if i.Line > 0 {
		loc = fmt.Sprintf("%s:%d:%d", source, i.Line, i.Column)
	}
	msg := i.Message
	if i.Path != "" {
		msg = i.Path + ": " + msg
	}
	return loc + ": " + msg
}

func refuseChanges(name string, c types.LocalNetConfigChanges) error {
	if c.Class == localnetconfig.ChangeNone || c.Class == localnetconfig.ChangeProvision {
		return nil
	}
	lines := []string{fmt.Sprintf("up cannot apply these changes to instance %s:", name)}
	for _, it := range c.Items {
		if it.Class != localnetconfig.ChangeNone && it.Class != localnetconfig.ChangeProvision {
			lines = append(lines, "  "+it.Path+": "+it.Reason)
		}
	}
	keep := "undo them in the file"
	if c.Basis == localnetconfig.BasisInferred {
		keep = "run up without --file"
	}
	lines = append(lines, fmt.Sprintf("To keep the instance, %s. To apply them, run `localnet remove %s`, which deletes its ledger data, and create it again from the file.", keep, name))
	return errors.New(strings.Join(lines, "\n"))
}

func (r *configRun) versionRequest(opts *UpOptions, existing *registry.State) versionRequest {
	tag := r.plan.SpliceVersion
	kept := existing != nil && existing.SpliceVersion == tag
	return versionRequest{tag: tag, reused: kept && opts.Version == "", allowUncurated: opts.AllowUncurated || kept}
}

func (r *configRun) memory() types.LocalNetConfigMemory {
	if r == nil {
		return types.LocalNetConfigMemory{}
	}
	return r.plan.Memory
}

func (r *configRun) declaresUsage() bool {
	return r != nil && provision.Declares(r.plan)
}

func readUpstream(path ...string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(path...))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (r *configRun) write(dataDir, projectDir string) error {
	alpha, err := readUpstream(projectDir, "env", render.AlphaEnv)
	if err != nil {
		return err
	}
	resources, err := readUpstream(projectDir, "resource-constraints.yaml")
	if err != nil {
		return err
	}
	r.output, err = render.Materialize(render.Input{Plan: r.plan, DataDir: dataDir, Upstream: render.Upstream{AlphaEnv: alpha, Resources: resources}})
	if err != nil {
		return err
	}
	return localnetconfig.Save(dataDir, r.in, r.plan)
}

func (r *configRun) topology(profiles []string, existing *registry.State) *registry.Topology {
	t := &registry.Topology{
		Profile:            cmp.Or(r.in.Builtin, registry.TopologyProfileCustom),
		Participants:       render.Participants(r.plan),
		DefaultParticipant: defaultValidator(r.plan),
		ConfigSource:       r.in.Source,
		ConfigBuiltin:      r.in.Builtin,
		ConfigDirs:         r.in.Dirs,
		ConfigDigest:       r.plan.Digest,
		ConfigStarted:      existing != nil && (!localnetconfig.FromFile(existing) || existing.Topology.ConfigStarted),
		DamlProject:        r.in.Project.Dir,
		DamlProjectDefault: r.in.Project.Default,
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

func defaultValidator(plan *types.LocalNetConfigPlan) string {
	first := localnetconfig.SVName
	for _, n := range plan.Nodes {
		if n.Name == registry.DefaultParticipant {
			return n.Name
		}
		if n.Kind == localnetconfig.NodeKindValidator && first == localnetconfig.SVName {
			first = n.Name
		}
	}
	return first
}

func sameConfig(a, b *registry.State) bool {
	digest := func(s *registry.State) string {
		if !localnetconfig.FromFile(s) {
			return ""
		}
		return s.Topology.ConfigDigest
	}
	return (a == nil) == (b == nil) && digest(a) == digest(b)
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

func hasDedicatedSynchronizers(profiles []string) bool {
	return slices.Contains(profiles, registry.TopologyProfileMultiSync)
}

func bootstrapUnproven(s *registry.State, containers []ContainerHealth) bool {
	return hasDedicatedSynchronizers(s.Profiles) &&
		!slices.ContainsFunc(containers, func(c ContainerHealth) bool { return c.Service == multiSyncStartup })
}

func lastUpUnfinished(s *registry.State) bool {
	return localnetconfig.FromFile(s) &&
		(s.Topology.ConfigPending || s.Status == registry.StatusCreating || s.Status == registry.StatusFailed)
}

func configPending(s *registry.State) bool { return s.Topology != nil && s.Topology.ConfigPending }
