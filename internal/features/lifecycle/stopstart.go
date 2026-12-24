package lifecycle

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"sync"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type composeStopper interface {
	StopContainers(ctx context.Context) error
}

type composeStarter interface {
	Start(ctx context.Context) error
	StartServices(ctx context.Context, services ...string) error
	WaitForHealthy(ctx context.Context) error
	synchronizerBootstrapper
}

type StopOptions struct {
	Name string

	NewRunner func(projectName, workDir string, logw io.Writer) composeStopper
}

type StartOptions struct {
	Name     string
	SkipWait bool
	Verify   bool

	NewRunner func(projectName, workDir string, logw io.Writer) composeStarter

	listContainers func(ctx context.Context, project string) ([]containers.Info, error)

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

	runUp := opts.runUp
	if runUp == nil {
		runUp = RunUp
	}

	state, err := registry.Read(opts.Name)
	if err := opts.refuseVerify(state, err); err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitUserError
	}
	if err == registry.ErrNotFound {
		_, _ = fmt.Fprintf(out,
			"No instance named %q yet — running localnet up...\n", opts.Name)
		return runUp(ctx, prog, &UpOptions{Name: opts.Name})
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}

	if state.Status == registry.StatusRunning {
		_, _ = fmt.Fprintf(out, "Canton LocalNet %q is already running.\n", state.Name)
		return opts.verify(ctx, prog)
	}
	if state.Status == registry.StatusPaused {
		_, _ = fmt.Fprintf(errw,
			"Instance %q is paused, not stopped. Run `localnet resume %s` (or `unpause`) to continue it.\n",
			state.Name, state.Name)
		return exitcode.ExitUserError
	}

	release, err := registry.Lock(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitUserError
	}
	release = sync.OnceFunc(release)
	defer release()
	if fresh, rerr := registry.Read(opts.Name); rerr == nil {
		state = fresh
	}
	bringUp := func(reason string) int {
		_, _ = fmt.Fprintf(out, "%s — running localnet up to create or replace its containers...\n", reason)
		release()
		return runUp(ctx, prog, &UpOptions{Name: state.Name, Version: state.SpliceVersion, SkipVerify: !opts.Verify})
	}
	if state.RestorePending {
		_, _ = fmt.Fprintln(errw, errRestorePending(state.Name))
		return exitcode.ExitUserError
	}
	if reason := needsUp(state); reason != "" {
		return bringUp(reason)
	}

	if _, err := removeLoaders(ctx, state.ComposeProject); err != nil {
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitRuntimeFailure
	}
	list := opts.listContainers
	if list == nil {
		list = containers.List
	}
	existing, listErr := list(ctx, state.ComposeProject)
	if listErr != nil || len(existing) == 0 {
		return bringUp(fmt.Sprintf("Containers for %q were removed", state.Name))
	}

	if code := fastStart(ctx, out, errw, opts, state, existing); code != exitcode.ExitSuccess {
		return code
	}
	return opts.verify(ctx, prog)
}

func fastStart(ctx context.Context, out, errw io.Writer, opts *StartOptions, state *registry.State, existing []containers.Info) int {
	_, _ = fmt.Fprintf(out, "Starting Canton LocalNet %q...\n", state.Name)

	bootstrapOnly := bootstrapServices(state.Profiles)
	var runner composeStarter
	if opts.NewRunner != nil {
		runner = opts.NewRunner(state.ComposeProject, state.ProjectDir, out)
	} else {
		cr := &docker.ComposeRunner{
			ProjectName:     state.ComposeProject,
			WorkDir:         state.ProjectDir,
			LogWriter:       out,
			OneShotServices: oneShotServicesFor(state),
			NotAwaited:      bootstrapOnly,
		}
		if len(bootstrapOnly) > 0 {
			env, envFiles, ctxErr := composeContext(state)
			if ctxErr != nil {
				_, _ = fmt.Fprintf(errw, "Warning: could not reconstruct compose context: %s\n", ctxErr)
			}
			cr.ComposeFiles = state.ComposeFiles
			cr.EnvFiles = envFiles
			cr.Env = env
			cr.Profiles = composeProfiles(state)
		}
		runner = cr
	}

	start := runner.Start
	if len(bootstrapOnly) > 0 {
		services := excludeServices(serviceNames(existing), bootstrapOnly)
		start = func(ctx context.Context) error { return runner.StartServices(ctx, services...) }
	}
	if err := start(ctx); err != nil {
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
		if len(bootstrapOnly) > 0 {
			if code := rerunBootstrap(ctx, errw, runner, state); code != exitcode.ExitSuccess {
				return code
			}
		}
	}

	for key, port := range CaptureInstancePorts(ctx, state) {
		state.Ports[key] = port
	}
	state.Status = registry.StatusRunning
	if err := registry.Write(state); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not persist post-start state: %s\n", err)
	}

	_, _ = fmt.Fprintf(out, "Canton LocalNet %q started.\n", state.Name)
	return exitcode.ExitSuccess
}
