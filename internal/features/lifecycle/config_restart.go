package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var removeProject = func(ctx context.Context, project string) error {
	return (&docker.ComposeRunner{ProjectName: project}).Stop(ctx, true)
}

func (o *UpOptions) replaces() bool { return o.ApplyRestart || o.Recreate }

func (o *UpOptions) restartConflicts(hasConfig bool) error {
	switch {
	case o.ApplyRestart && o.Recreate:
		return errors.New("--apply-restart and --recreate exclude each other: --recreate already starts the instance from scratch")
	case o.replaces() && !hasConfig:
		return errors.New("--apply-restart and --recreate apply a LocalNet config; pass the file with --file")
	}
	return nil
}

func acceptedBefore(existing *registry.State, digest string) bool {
	return localnetconfig.FromFile(existing) && existing.Topology.ApplyPending && existing.Topology.Digest == digest
}

func neverApplied(existing *registry.State) bool {
	return localnetconfig.FromFile(existing) && existing.Topology.Applied == ""
}

func (o *UpOptions) refuseChanges(r *configRun, existing *registry.State) error {
	c := r.changes
	keep := "undo them in the file"
	if localnetconfig.Unapplied(existing) {
		keep += ", or run up without --file to finish the last change"
	}
	var why string
	switch {
	case c.Class == localnetconfig.ChangeNone, r.fromScratch:
		return nil
	case c.Class != localnetconfig.ChangeRecreate && (o.ApplyRestart || neverApplied(existing) || acceptedBefore(existing, r.plan.Digest)):
		return nil
	case c.Basis == localnetconfig.BasisInferred:
		why = fmt.Sprintf("instance %s was not created from a LocalNet config, so up changes it only with --apply-restart, which keeps the ledger data, or with --recreate, which deletes it", o.Name)
		if c.Class == localnetconfig.ChangeRecreate {
			why = fmt.Sprintf("instance %s was not created from a LocalNet config, and these changes need a new ledger, so up applies them only with --recreate, which deletes the ledger data", o.Name)
		}
		keep = "run up without --file"
	case c.Class == localnetconfig.ChangeProvision:
		return nil
	case c.Class == localnetconfig.ChangeRestart:
		why = "these changes replace the containers of the instance, so up applies them only with --apply-restart, which keeps the ledger data"
	default:
		why = "these changes need a new ledger, so up applies them only with --recreate, which deletes the ledger data"
	}
	lines := append([]string{why + ":"}, changeLines(*c)...)
	lines = append(lines, fmt.Sprintf("To keep the instance as it is, %s.", keep))
	return errors.New(strings.Join(lines, "\n"))
}

func (o *UpOptions) startsOver(s *registry.State) bool {
	return o.Recreate || s != nil && s.RemovalPending
}

func (o *UpOptions) stopFirst(ctx context.Context, prog progress.Progress, prior *registry.State) int {
	live, err := liveContainersExist(ctx, prior.ComposeProject, listProjectContainers)
	if err != nil && o.ApplyRestart {
		return failTakeDown(ctx, prog, fmt.Sprintf("Failed to list the containers of %q", o.Name), err)
	}
	if !live {
		return exitcode.ExitSuccess
	}
	reason := fmt.Sprintf("the last operation on %q did not finish", o.Name)
	if o.ApplyRestart {
		reason = fmt.Sprintf("--apply-restart replaces the containers of %q", o.Name)
	}
	prog.Warn(reason + "; stopping its containers before starting again (volumes are kept)")
	if err := MarkStatus(prior, registry.StatusStopping); err != nil {
		prog.FailStep(progress.StepPersistState, "Failed to write registry state", err)
		return exitcode.ExitRuntimeFailure
	}
	if err := stopProjectContainers(ctx, prior.ComposeProject); err != nil {
		markDown(ctx, prior, prog.Err())
		return failTakeDown(ctx, prog, fmt.Sprintf("Failed to stop the containers of %q", o.Name), err)
	}
	return exitcode.ExitSuccess
}

func (o *UpOptions) removeFirst(ctx context.Context, prog progress.Progress, state *registry.State, ports map[string]int) int {
	reason := "--recreate removes"
	if !o.Recreate {
		reason = "the last --recreate did not finish; removing"
	}
	prog.Warn(fmt.Sprintf("%s the containers and volumes of %q, including its ledger data", reason, o.Name))
	err := forgetFiles(state.DataDir)
	if err == nil {
		err = removeProject(ctx, state.ComposeProject)
	}
	if err != nil {
		state.Ports = map[string]int{}
		maps.Copy(state.Ports, ports)
		markDown(ctx, state, prog.Err())
		return failTakeDown(ctx, prog, fmt.Sprintf("Failed to remove the containers and volumes of %q", o.Name), err)
	}
	state.RemovalPending = false
	if err := registry.Write(state); err != nil {
		prog.FailStep(progress.StepPersistState, "Failed to write registry state", err)
		return exitcode.ExitRuntimeFailure
	}
	return exitcode.ExitSuccess
}

func (r *configRun) recordStart(prog progress.Progress, state *registry.State) int {
	if r == nil {
		return exitcode.ExitSuccess
	}
	data, err := localnetconfig.EncodeUnfinished(state, r.plan)
	if err == nil && data != nil {
		err = replaceFile(filepath.Join(r.output.Dir, localnetconfig.PlanFile), data)
	}
	if err != nil {
		markFailed(state, prog.Err())
		prog.FailStep(progress.StepStartServices, "Could not save the plan of the LocalNet config", progress.WithCode(err, ErrCodeSaveConfig))
		return exitcode.ExitRuntimeFailure
	}
	return exitcode.ExitSuccess
}

func markDown(ctx context.Context, state *registry.State, errw io.Writer) {
	status := registry.StatusFailed
	if ctx.Err() != nil {
		status = registry.StatusPartial
	}
	if err := MarkStatus(state, status); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not record status %s in registry: %s\n", status, err)
	}
}

func failTakeDown(ctx context.Context, prog progress.Progress, summary string, err error) int {
	if ctx.Err() != nil {
		prog.FailStep(progress.StepPersistState, "Interrupted while taking the instance down", nil)
		return exitcode.ExitTimeout
	}
	prog.FailStep(progress.StepPersistState, summary, err)
	return exitcode.ExitRuntimeFailure
}

func forgetLedger(prior *registry.State) {
	prior.Parties = nil
	prior.Tokens = nil
	prior.ImageDigests = nil
	if prior.Topology != nil {
		prior.Topology.Applied = ""
	}
}

func forgetFiles(dataDir string) error {
	for _, file := range []string{localnetconfig.PlanFile, localnetconfig.ProvisionFile, localnetconfig.VerifyFile} {
		if err := os.Remove(filepath.Join(dataDir, localnetconfig.DirName, file)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("forget what the old ledger held: %w", err)
		}
	}
	return nil
}
