package lifecycle

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type composeStopper interface {
	StopContainers(ctx context.Context) error
}

type composeStarter interface {
	Start(ctx context.Context) error
	WaitForHealthy(ctx context.Context) error
}

type StopOptions struct {
	Name string

	NewRunner func(projectName, workDir string, logw io.Writer) composeStopper
}

type StartOptions struct {
	Name     string
	SkipWait bool

	NewRunner func(projectName, workDir string, logw io.Writer) composeStarter

	runUp func(ctx context.Context, prog progress.Progress, opts *UpOptions) int
}

func RunStop(ctx context.Context, out, errw io.Writer, opts *StopOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := instancename.ValidateName(opts.Name); err != nil {
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitUserError
	}
	release, err := registry.Lock(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitUserError
	}
	defer release()

	state, err := registry.Read(opts.Name)
	if err == registry.ErrNotFound {
		_, _ = fmt.Fprintf(errw,
			"No instance named %q is registered. Run `localnet up %s` first.\n",
			opts.Name, opts.Name)
		return exitcode.ExitUserError
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}
	view, err := probeRuntime(ctx, state)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Cannot inspect instance %q: %s\n", state.Name, err)
		return exitcode.ExitRuntimeFailure
	}
	state.Status = view.status
	if state.Status == registry.StatusStopped {
		_, _ = fmt.Fprintf(out, "Canton LocalNet %q is already stopped.\n", state.Name)
		return exitcode.ExitSuccess
	}
	if state.Status != registry.StatusRunning && state.Status != registry.StatusPaused {
		_, _ = fmt.Fprintf(errw,
			"Instance %q is %s, not running — cannot stop it. Use `localnet down %s` to tear it down.\n",
			state.Name, state.Status, state.Name)
		return exitcode.ExitUserError
	}

	_, _ = fmt.Fprintf(out, "Stopping Canton LocalNet %q...\n", state.Name)

	state.Status = registry.StatusStopping
	if werr := registry.Write(state); werr != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not persist stopping state: %s\n", werr)
	}

	var runner composeStopper
	if opts.NewRunner != nil {
		runner = opts.NewRunner(state.ComposeProject, state.ProjectDir, out)
	} else {
		runner = &docker.ComposeRunner{
			ProjectName: state.ComposeProject,
			WorkDir:     state.ProjectDir,
			LogWriter:   out,
		}
	}

	if err := runner.StopContainers(ctx); err != nil {
		if ctx.Err() != nil {
			_, _ = fmt.Fprintln(errw, "Interrupted during docker compose stop — retry once the host is idle")
			state.Status = registry.StatusPartial
			_ = registry.Write(state)
			return exitcode.ExitTimeout
		}
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		state.Status = registry.StatusFailed
		_ = registry.Write(state)
		return exitcode.ExitRuntimeFailure
	}

	state.Status = registry.StatusStopped
	if werr := registry.Write(state); werr != nil {
		_, _ = fmt.Fprintf(errw, "Warning: services stopped but registry write failed: %s\n", werr)
	}
	_, _ = fmt.Fprintf(out,
		"Canton LocalNet %q stopped (containers preserved). Run `localnet start %s` to resume.\n",
		state.Name, state.Name)
	return exitcode.ExitSuccess
}

func RunStart(ctx context.Context, prog progress.Progress, out, errw io.Writer, opts *StartOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := instancename.ValidateName(opts.Name); err != nil {
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitUserError
	}

	result := startExisting(ctx, out, errw, opts)
	if result.missing {
		_, _ = fmt.Fprintf(out, "No instance named %q yet — running localnet up...\n", opts.Name)
	} else if result.unfinished {
		_, _ = fmt.Fprintf(out, "The last up of %q did not finish — running localnet up again...\n", opts.Name)
	} else if result.recreate != nil {
		_, _ = fmt.Fprintf(out, "Containers for %q were removed — running localnet up to recreate them...\n", opts.Name)
	} else {
		return result.exit
	}
	runUp := opts.runUp
	if runUp == nil {
		runUp = RunUp
	}
	return runUp(ctx, prog, result.recreate)
}

type startResult struct {
	exit       int
	recreate   *UpOptions
	missing    bool
	paused     bool
	unfinished bool
}

func startExisting(ctx context.Context, out, errw io.Writer, opts *StartOptions) startResult {
	release, err := registry.Lock(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return startResult{exit: exitcode.ExitUserError}
	}
	defer release()
	state, err := registry.Read(opts.Name)
	if err == registry.ErrNotFound {
		return startResult{missing: true, recreate: &UpOptions{Name: opts.Name}}
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return startResult{exit: exitcode.ExitRuntimeFailure}
	}
	view, err := probeRuntime(ctx, state)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Cannot inspect instance %q: %s\n", state.Name, err)
		return startResult{exit: exitcode.ExitRuntimeFailure}
	}
	if len(view.services) == 0 {
		return startResult{recreate: &UpOptions{Name: state.Name, Version: state.SpliceVersion}}
	}
	if view.status == registry.StatusPaused {
		_, _ = fmt.Fprintf(errw, "Instance %q is paused, not stopped. Run `localnet resume %s` (or `unpause`) to continue it.\n", state.Name, state.Name)
		return startResult{exit: exitcode.ExitUserError, paused: true}
	}
	if lastUpUnfinished(state) {
		return startResult{recreate: &UpOptions{Name: state.Name, Version: state.SpliceVersion}, unfinished: true}
	}
	if view.status == registry.StatusRunning {
		_, _ = fmt.Fprintf(out, "Canton LocalNet %q is already running.\n", state.Name)
		return startResult{exit: exitcode.ExitSuccess}
	}
	return startResult{exit: fastStart(ctx, out, errw, opts, state)}
}

func fastStart(ctx context.Context, out, errw io.Writer, opts *StartOptions, state *registry.State) int {
	_, _ = fmt.Fprintf(out, "Starting Canton LocalNet %q...\n", state.Name)

	var runner composeStarter
	if opts.NewRunner != nil {
		runner = opts.NewRunner(state.ComposeProject, state.ProjectDir, out)
	} else {
		runner = &docker.ComposeRunner{
			ProjectName:     state.ComposeProject,
			WorkDir:         state.ProjectDir,
			LogWriter:       out,
			OneShotServices: oneShotServicesFor(state),
		}
	}

	if err := runner.Start(ctx); err != nil {
		if ctx.Err() != nil {
			_, _ = fmt.Fprintln(errw, "Interrupted during docker compose start — retry once the host is idle")
			return exitcode.ExitTimeout
		}
		_, _ = fmt.Fprintf(errw,
			"%s\nIf containers were removed, run `localnet up %s` instead.\n",
			err, state.Name)
		return exitcode.ExitRuntimeFailure
	}

	if !opts.SkipWait {
		if err := runner.WaitForHealthy(ctx); err != nil {
			if ctx.Err() != nil {
				_, _ = fmt.Fprintln(errw, "Interrupted while waiting for services to become healthy")
				return exitcode.ExitTimeout
			}
			_, _ = fmt.Fprintf(errw, "Services did not become healthy after start: %s\n", err)
			state.Status = registry.StatusPartial
			_ = registry.Write(state)
			return exitcode.ExitTimeout
		}
	}

	for key, port := range CaptureCantonPorts(ctx, state.ComposeProject, participants.List(state)) {
		state.Ports[key] = port
	}
	state.Status = registry.StatusRunning
	if err := registry.Write(state); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not persist post-start state: %s\n", err)
	}

	_, _ = fmt.Fprintf(out, "Canton LocalNet %q started.\n", state.Name)
	return exitcode.ExitSuccess
}
