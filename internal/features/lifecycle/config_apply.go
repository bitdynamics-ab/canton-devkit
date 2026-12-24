package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

func ApplyConfig(ctx context.Context, prog progress.Progress, name string, opts localnetconfig.ApplyOptions) int {
	if opts.Replaces() {
		return RunUp(ctx, prog, &UpOptions{Name: name, Config: opts.Input, ApplyRestart: opts.ApplyRestart, Recreate: opts.Recreate})
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	prog.StartStep(progress.StepAcquireLock, "")
	refuse := func(summary string, err error) int {
		prog.FailStep(progress.StepAcquireLock, summary, err)
		return exitcode.ExitUserError
	}
	if err := provision.CheckPhase(opts.Phase); err != nil {
		return refuse("Invalid apply request", err)
	}
	if _, err := registry.Read(name); errors.Is(err, registry.ErrNotFound) {
		return refuse(fmt.Sprintf("No instance named %q is registered", name), fmt.Errorf("create it with `%s`", upWith(name, orNamedFile(opts.Input), "")))
	}
	release, err := registry.Lock(name)
	if err != nil {
		return refuse(err.Error(), nil)
	}
	defer release()
	state, err := registry.ReadWithDataDir(name)
	if err == nil {
		err = refuseApply(state, opts)
	}
	if err != nil {
		return refuse(fmt.Sprintf("Cannot apply a LocalNet config to %s", name), err)
	}
	prog.FinishStep(progress.StepAcquireLock, "")

	run, code := loadConfig(prog, &UpOptions{Name: name, Config: opts.Input}, state)
	if code != exitcode.ExitSuccess {
		return code
	}
	if code := run.planFor(prog, name, state, refuseToApply(name, opts)); code != exitcode.ExitSuccess {
		return code
	}
	run.describeApply(prog, name, opts)
	if code := run.applyStep(ctx, prog, state, opts); code != exitcode.ExitSuccess {
		return code
	}
	if code := verifyStep(ctx, prog, name, check.Request{StrictBalances: true}); code != exitcode.ExitSuccess {
		return code
	}
	if opts.Phase != "" {
		prog.Done(fmt.Sprintf("Ran the %s phase on %s and verified the instance against its LocalNet config", opts.Phase, name))
	} else {
		prog.Done(fmt.Sprintf("Applied the LocalNet config to %s and verified it", name))
	}
	return exitcode.ExitSuccess
}

func upWith(name string, in *localnetconfig.Input, flag string) string {
	command := localnetCommand + "up " + name
	if in != nil {
		command += " --file " + fileArgument(in)
	}
	return strings.TrimSpace(command + " " + flag)
}

func fileArgument(in *localnetconfig.Input) string {
	return snapshotfile.Source{Path: strings.TrimPrefix(in.Source, localnetconfig.BuiltinSource), Uploaded: in.Source == ""}.Argument()
}

func orNamedFile(in *localnetconfig.Input) *localnetconfig.Input {
	if in == nil {
		return &localnetconfig.Input{}
	}
	return in
}

func RefuseApply(name string, opts localnetconfig.ApplyOptions) error {
	state, err := registry.ReadWithDataDir(name)
	if err != nil {
		return err
	}
	if refuseApply(state, opts) == nil {
		return nil
	}
	if state, err = readUnlessBusy(state); err != nil {
		return err
	}
	return refuseApply(state, opts)
}

func refuseApply(s *registry.State, opts localnetconfig.ApplyOptions) error {
	name, unfinished := s.Name, needsUp(s)
	switch {
	case s.RestorePending:
		return progress.WithCode(errRestorePending(name), ErrCodeRestorePending)
	case !localnetconfig.FromFile(s) && (opts.Input == nil || !opts.Replaces()):
		return fmt.Errorf("%w; move it to one with `%s`", localnetconfig.ErrNotFromFile, upWith(name, orNamedFile(opts.Input), "--apply-restart"))
	case opts.Replaces():
		return nil
	case s.Status == registry.StatusPaused:
		return notRunning("%s is paused; continue it with `%sresume %s`, then apply again", name, localnetCommand, name)
	case s.Status == registry.StatusRunning && unfinished != "":
		return notRunning("%s; finish it with `%sdown %s` and `%s`, then apply again", unfinished, localnetCommand, name, upWith(name, nil, ""))
	case s.Status == registry.StatusRunning:
		return nil
	case s.Status == registry.StatusStopped && unfinished == "":
		return notRunning("%s is stopped; start it with `%sstart %s`, then apply again", name, localnetCommand, name)
	}
	return notRunning("%s is %s; bring it up with `%s`, then apply again", name, s.Status, upWith(name, nil, ""))
}

func notRunning(format string, args ...any) error {
	return progress.WithCode(fmt.Errorf(format, args...), ErrCodeNotRunning)
}

func refuseToApply(name string, opts localnetconfig.ApplyOptions) func(*configRun, *registry.State) error {
	return func(r *configRun, _ *registry.State) error {
		var why, remedy string
		switch {
		case r.changes.Class == localnetconfig.ChangeRestart:
			why = "these changes replace the containers of the instance"
			remedy = fmt.Sprintf("Apply them with `%s`, which keeps the ledger data.", upWith(name, opts.Input, "--apply-restart"))
		case r.changes.Class == localnetconfig.ChangeRecreate:
			why = "these changes need a new ledger"
			remedy = fmt.Sprintf("Apply them with `%s`, which deletes the ledger data.", upWith(name, opts.Input, "--recreate"))
		case r.changes.Class == localnetconfig.ChangeProvision && opts.Phase != "":
			why = "--phase runs one phase of the applied LocalNet config again, and the file changes that config"
			remedy = "Apply the changes without --phase first."
		default:
			return nil
		}
		return errors.New(strings.Join(append(append([]string{why + ":"}, changeLines(*r.changes)...), remedy), "\n"))
	}
}

func (r *configRun) describeApply(prog progress.Progress, name string, opts localnetconfig.ApplyOptions) {
	changes := changeLines(*r.changes)
	switch {
	case opts.Phase != "":
		_, _ = fmt.Fprintf(prog.Out(), "Running the %s phase of the LocalNet config of %s again.\n", opts.Phase, name)
	case opts.Input == nil && len(changes) == 0:
		_, _ = fmt.Fprintf(prog.Out(), "The saved LocalNet config changes nothing on %s; provisioning it again.\n", name)
	case len(changes) == 0:
		_, _ = fmt.Fprintf(prog.Out(), "%s changes nothing on %s; provisioning it again.\n", r.in.Label(), name)
	default:
		_, _ = fmt.Fprintf(prog.Out(), "Applying %d change%s to %s:\n%s\n", len(changes), pluralS(len(changes)), name, strings.Join(changes, "\n"))
	}
}

func (r *configRun) applyStep(ctx context.Context, prog progress.Progress, state *registry.State, opts localnetconfig.ApplyOptions) int {
	only, again := provision.Phase(opts.Phase), "apply again"
	if opts.Input != nil {
		again = "apply the file again"
	}
	r.output = &render.Output{Dir: filepath.Join(state.DataDir, localnetconfig.DirName)}
	prog.StartStep(progress.StepProvision, string(only))
	report := &provision.Report{}
	if r.declaresItems() {
		var err error
		if report, err = r.provision(ctx, prog, state, only); err != nil {
			if ctx.Err() != nil {
				prog.FailStep(progress.StepProvision, "Interrupted while provisioning the LocalNet config", nil)
				return exitcode.ExitTimeout
			}
			prog.FailStep(progress.StepProvision, "Provisioning the LocalNet config failed",
				progress.WithCode(fmt.Errorf("%w; the instance keeps running with what is in place, so fix this and %s to create what is missing", err, again), ErrCodeProvision))
			return exitcode.ExitRuntimeFailure
		}
		_, _ = fmt.Fprintf(prog.Out(), "Provisioned the LocalNet config: %s. Report: %s\n", report.Summary(), r.reportPath())
	}
	if err := r.recordApply(state, report, only); err != nil {
		prog.FailStep(progress.StepProvision, "Could not save the plan of the LocalNet config",
			progress.WithCode(fmt.Errorf("%w; the changes are in place, but %s so DevKit records them", err, again), ErrCodeSaveConfig))
		return exitcode.ExitRuntimeFailure
	}
	prog.FinishStep(progress.StepProvision, report.Summary())
	return exitcode.ExitSuccess
}

func (r *configRun) recordApply(state *registry.State, report *provision.Report, only provision.Phase) error {
	if only == "" {
		r.recordPackages(report)
		return r.commitApply(state)
	}
	if len(report.DARs) == 0 {
		return nil
	}
	data, err := localnetconfig.EncodeProvisionedDARs(state, report.DARs)
	if data == nil || err != nil {
		return err
	}
	return replaceFile(filepath.Join(r.output.Dir, localnetconfig.PlanFile), data)
}

func (r *configRun) commitApply(state *registry.State) error {
	if err := replaceFile(filepath.Join(r.output.Dir, localnetconfig.InputFile), r.in.YAML); err != nil {
		return fmt.Errorf("copy the LocalNet config: %w", err)
	}
	if err := r.savePlan(); err != nil {
		return err
	}
	r.describe(state.Topology)
	state.Topology.Applied = r.plan.Digest
	return registry.Write(state)
}
