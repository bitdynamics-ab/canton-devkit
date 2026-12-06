package localnet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology/render"
)

type TopologyApplyOptions struct {
	Name     string
	Topology *TopologyInput
	Phase    string
}

func TopologyApplyOptionsFromRequest(name string, req types.TopologyApplyRequest) *TopologyApplyOptions {
	opts := &TopologyApplyOptions{Name: name, Phase: req.Phase}
	if req.YAML != "" {
		opts.Topology = &TopologyInput{YAML: []byte(req.YAML), Project: topology.CurrentProject()}
		if req.BaseDir != "" {
			opts.Topology.Dirs = []string{req.BaseDir}
		}
	}
	return opts
}

func applyFail(prog Progress, step Step, summary string, err error) int {
	prog.StartStep(step, "")
	prog.FailStep(step, summary, err)
	return ExitUserError
}

func RunTopologyApply(ctx context.Context, prog Progress, opts *TopologyApplyOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := ValidateName(opts.Name); err != nil {
		return applyFail(prog, StepLoadTopology, "Invalid instance name", err)
	}
	if opts.Phase != "" && !slices.Contains(provision.Phases(), provision.Phase(opts.Phase)) {
		return applyFail(prog, StepLoadTopology, "Unknown provisioning phase", fmt.Errorf("--phase %q is not one of %s", opts.Phase, provision.PhaseNames()))
	}
	if code := applyTarget(prog, opts.Name); code != ExitSuccess {
		return code
	}

	prog.StartStep(StepAcquireLock, "")
	release, err := registry.Lock(opts.Name)
	if err != nil {
		prog.FailStep(StepAcquireLock, err.Error(), nil)
		return ExitUserError
	}
	defer release()
	prog.FinishStep(StepAcquireLock, "")

	state, err := registry.Read(opts.Name)
	if err != nil {
		return applyFail(prog, StepLoadTopology, "Cannot read the instance", err)
	}
	if state.Status != registry.StatusRunning {
		return applyFail(prog, StepLoadTopology, fmt.Sprintf("%s is not running", opts.Name), fmt.Errorf(
			"topology apply changes a running instance, and %s is %s; start it with `canton-devkit localnet start %s`, or apply the file with `canton-devkit localnet up %s -f <file>`",
			opts.Name, state.Status, opts.Name, opts.Name))
	}

	run, code := loadTopology(prog, &UpOptions{Name: opts.Name, Topology: opts.Topology}, state)
	if code != ExitSuccess {
		return code
	}
	if code := run.planApply(prog, state, opts); code != ExitSuccess {
		return code
	}

	if provision.Declares(run.plan) {
		prog.StartStep(StepProvision, phaseDetail(opts.Phase))
		report, err := run.provision(ctx, prog, state, provision.Phase(opts.Phase))
		if err != nil {
			if ctx.Err() != nil {
				prog.FailStep(StepProvision, "Interrupted while provisioning the topology", nil)
				return ExitTimeout
			}
			prog.FailStep(StepProvision, "Provisioning the topology failed", WithCode(err, ErrCodeProvision))
			return ExitRuntimeFailure
		}
		prog.FinishStep(StepProvision, report.Summary())
		_, _ = fmt.Fprintf(prog.Out(), "Provisioned the topology: %s. Report: %s\n", report.Summary(), filepath.Join(run.output.Dir, TopologyProvisionFile))
	}

	if opts.Phase == "" {
		if err := run.commitApply(state); err != nil {
			prog.StartStep(StepProvision, "")
			prog.FailStep(StepProvision, "Could not save the topology plan", WithCode(err, ErrCodeSaveTopology))
			return ExitRuntimeFailure
		}
	}

	if code := verifyAfterUp(ctx, prog, opts.Name, CheckRequest{StrictBalances: true}); code != ExitSuccess {
		return code
	}
	if opts.Phase != "" {
		prog.Done(fmt.Sprintf("Ran the %s phase on %s and verified it against the topology", opts.Phase, opts.Name))
	} else {
		prog.Done(fmt.Sprintf("Applied the topology to %s and verified it", opts.Name))
	}
	return ExitSuccess
}

func phaseDetail(phase string) string {
	if phase == "" {
		return ""
	}
	return "phase " + phase
}

func applyTarget(prog Progress, name string) int {
	state, err := registry.Read(name)
	switch {
	case errors.Is(err, registry.ErrNotFound):
		return applyFail(prog, StepLoadTopology, fmt.Sprintf("No instance named %s", name), fmt.Errorf("create it with `canton-devkit localnet up %s -f <file>`", name))
	case err != nil:
		return applyFail(prog, StepLoadTopology, "Cannot read the instance", err)
	case state.Topology == nil || state.Topology.Digest == "":
		return applyFail(prog, StepLoadTopology, fmt.Sprintf("%s: %s", name, ErrNoTopology), fmt.Errorf("apply a topology to it with `canton-devkit localnet up %s -f <file>` once it is stopped", name))
	}
	return ExitSuccess
}

func (r *topologyRun) planApply(prog Progress, state *registry.State, opts *TopologyApplyOptions) int {
	prog.StartStep(StepPlan, "")
	prior, basis, err := baseline(state.Name, state)
	if err != nil {
		prog.FailStep(StepPlan, "The topology changes cannot be checked", err)
		return ExitUserError
	}
	if prior == nil {
		prog.FailStep(StepPlan, "Nothing was applied yet", fmt.Errorf("%s has no applied topology plan; finish creating it with `canton-devkit localnet up %s`", state.Name, state.Name))
		return ExitUserError
	}
	plan, issues := topology.NewPlan(r.file, topology.PlanInput{Instance: state.Name, Dirs: r.in.Dirs, Prior: prior})
	if failed := reportIssues(prog, r.in, issues); failed != nil {
		prog.FailStep(StepPlan, fmt.Sprintf("%s cannot be planned", r.in.label()), failed)
		return ExitUserError
	}
	changes := topology.Diff(state.Name, basis, prior, plan)
	if err := refuseApply(state.Name, r.in, changes, opts.Phase); err != nil {
		prog.FailStep(StepPlan, "The topology changes cannot be applied to the running instance", err)
		return ExitUserError
	}
	r.plan, r.changes = plan, &changes
	r.output = &render.Output{Dir: TopologyDir(state.Name)}
	prog.FinishStep(StepPlan, "changes: "+changes.Class)
	out := prog.Out()
	switch pending := changeLines(changes); {
	case opts.Phase != "":
		_, _ = fmt.Fprintf(out, "Running the %s phase of the topology applied to %s again.\n", opts.Phase, state.Name)
	case len(pending) == 0:
		_, _ = fmt.Fprintf(out, "%s has no changes against %s; provisioning its topology again.\n", r.in.label(), state.Name)
	default:
		_, _ = fmt.Fprintf(out, "Applying %d %s to %s:\n%s\n", len(pending), plural(len(pending), "change", "changes"), state.Name, strings.Join(pending, "\n"))
	}
	return ExitSuccess
}

func refuseApply(name string, in *TopologyInput, c types.TopologyChanges, phase string) error {
	file := "<file>"
	if in.Source != "" && !strings.HasPrefix(in.Source, BuiltinTopologySource) {
		file = in.Source
	}
	var why, remedy string
	switch {
	case c.Class == topology.ChangeRestart:
		why = "these changes need the instance's containers recreated"
		remedy = fmt.Sprintf("Apply them with `canton-devkit localnet up %s -f %s --apply-restart`; the ledger data is kept.", name, file)
	case c.Class == topology.ChangeRecreate:
		why = "these changes need a new instance"
		remedy = fmt.Sprintf("Recreate it with `canton-devkit localnet up %s -f %s --recreate`, which deletes its ledger data, or remove it with `localnet remove %s` and create it again.", name, file, name)
	case phase != "" && c.Class == topology.ChangeProvision:
		why = "--phase re-runs one phase of the applied topology, and the file changes it"
		remedy = fmt.Sprintf("Apply the changes without --phase first: `canton-devkit localnet topology apply %s -f %s`.", name, file)
	default:
		return nil
	}
	lines := append([]string{why + ":"}, changeLines(c)...)
	return errors.New(strings.Join(append(lines, remedy), "\n"))
}

func (r *topologyRun) commitApply(state *registry.State) error {
	if err := os.WriteFile(filepath.Join(r.output.Dir, TopologyInputFile), r.in.YAML, 0o644); err != nil {
		return fmt.Errorf("copy the topology input: %w", err)
	}
	if err := r.saveBaseline(); err != nil {
		return err
	}
	state.Topology.Source = r.in.Source
	state.Topology.Dirs = r.in.Dirs
	state.Topology.DamlProject, state.Topology.DamlProjectDefault = r.in.Project.Dir, r.in.Project.Default
	state.Topology.Digest = r.plan.Digest
	state.Topology.Applied = r.plan.Digest
	return registry.Write(state)
}

func ExportTopology(name string) (types.TopologyExportResponse, error) {
	name, err := resolveInstanceName(name)
	if err != nil {
		return types.TopologyExportResponse{}, err
	}
	state, err := registry.Read(name)
	if err != nil {
		return types.TopologyExportResponse{}, err
	}
	resp := types.TopologyExportResponse{SchemaVersion: types.SchemaVersion, Instance: name}
	if state.Topology == nil || state.Topology.Digest == "" {
		resp.Basis, resp.YAML = topology.BasisInferred, string(topology.ImplicitYAML(state))
		return resp, nil
	}
	in, err := savedTopologyInput(name, state)
	if err != nil {
		return types.TopologyExportResponse{}, err
	}
	resp.Basis, resp.YAML = topology.BasisSaved, string(in.YAML)
	return resp, nil
}
