package lifecycle

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type composeDowner interface {
	Stop(ctx context.Context, removeVolumes bool) error
}

type DownOptions struct {
	Name      string
	KeepCache bool

	NewRunner func(projectName string, composeFiles, envFiles, env []string, workDir string, logw io.Writer) composeDowner
}

func RunDown(ctx context.Context, out io.Writer, errw io.Writer, opts *DownOptions) int {
	return runDownWithProgress(ctx, progress.NewOperationTextProgress(out, errw), opts)
}

func runDownWithProgress(ctx context.Context, prog progress.Progress, opts *DownOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	out, errw := prog.Out(), prog.Err()
	steps := progress.NewOperationSteps(prog)
	steps.Start(progress.StepPreflight, opts.Name)

	release, err := registry.Lock(opts.Name)
	if err != nil {
		return steps.Exit(exitcode.ExitUserError, err)
	}
	defer release()

	state, err := registry.Read(opts.Name)
	if err == registry.ErrNotFound {
		if delErr := registry.Delete(opts.Name); delErr != nil {
			_, _ = fmt.Fprintf(errw, "Warning: could not scrub orphan registry entry: %s\n", delErr)
		}
		_, _ = fmt.Fprintf(out, "No instance named %q is registered. Nothing to do.\n", opts.Name)
		steps.Done(fmt.Sprintf("no instance named %q is registered", opts.Name))
		return exitcode.ExitSuccess
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		steps.Fail("", err)
		return exitcode.ExitRuntimeFailure
	}

	_, _ = fmt.Fprintf(out, "Stopping Canton LocalNet %q (Splice %s)...\n",
		state.Name, state.SpliceVersion)

	state.Status = registry.StatusStopping
	if err := registry.Write(state); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not persist stopping state: %s\n", err)
	}

	env, envFiles, err := composeContext(state)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not reconstruct compose context: %s\n", err)
	}

	var runner composeDowner
	if opts.NewRunner != nil {
		runner = opts.NewRunner(state.ComposeProject, state.ComposeFiles, envFiles, env, state.ProjectDir, out)
	} else {
		runner = &docker.ComposeRunner{
			ProjectName:  state.ComposeProject,
			ComposeFiles: state.ComposeFiles,
			EnvFiles:     envFiles,
			Env:          env,
			WorkDir:      state.ProjectDir,
			LogWriter:    out,
			Profiles:     composeProfiles(state),
		}
	}
	if err := releaseSharedObservability(ctx, state); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: shared observability: %s\n", err)
	}
	steps.Start(progress.StepStopServices, state.ComposeProject)
	if err := runner.Stop(ctx, false); err != nil {
		if ctx.Err() != nil {
			_, _ = fmt.Fprintln(errw, "Interrupted during docker compose down — retry once the host is idle")
			steps.Fail("Interrupted during docker compose down", ctx.Err())
			state.Status = registry.StatusPartial
			_ = registry.Write(state)
			return exitcode.ExitTimeout
		}
		_, _ = fmt.Fprintf(errw,
			"docker compose down failed: %s\nRegistry state preserved at %s. "+
				"Re-run `localnet down %s` once the host is healthy.\n",
			err, state.DataDir, state.Name)
		steps.Fail("docker compose down failed", err)
		state.Status = registry.StatusFailed
		if werr := registry.Write(state); werr != nil {
			_, _ = fmt.Fprintf(errw, "Warning: could not persist failed state: %s\n", werr)
		}
		return exitcode.ExitRuntimeFailure
	}

	steps.Finish(state.ComposeProject)
	state.Status = registry.StatusStopped
	if err := registry.Write(state); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: state update failed: %s\n", err)
	}

	_ = DeregisterInstanceAndTeardownIfIdle(ctx, state.Name, io.Discard)

	_, _ = fmt.Fprintf(out, "Canton LocalNet %q stopped.\n", state.Name)
	steps.Done(fmt.Sprintf("Canton LocalNet %q stopped", state.Name))
	return exitcode.ExitSuccess
}
