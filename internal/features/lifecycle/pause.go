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
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type composePauser interface {
	Pause(ctx context.Context) error
	Unpause(ctx context.Context) error
}

type PauseOptions struct {
	Name string

	NewRunner func(projectName string, composeFiles, envFiles, env []string, workDir string, logw io.Writer) composePauser
}

func RunPause(ctx context.Context, out, errw io.Writer, opts *PauseOptions) int {
	return runPauseTransition(ctx, out, errw, opts, transitionPause)
}

func RunResume(ctx context.Context, out, errw io.Writer, opts *PauseOptions) int {
	return runPauseTransition(ctx, out, errw, opts, transitionResume)
}

type pauseTransition struct {
	verb       string
	noun       string
	done       string
	requireOld registry.Status
	newStatus  registry.Status
	apply      func(ctx context.Context, r composePauser) error
}

var (
	transitionPause = pauseTransition{
		verb: "Pausing", noun: "pause", done: "paused",
		requireOld: registry.StatusRunning, newStatus: registry.StatusPaused,
		apply: func(ctx context.Context, r composePauser) error { return r.Pause(ctx) },
	}
	transitionResume = pauseTransition{
		verb: "Resuming", noun: "resume", done: "resumed",
		requireOld: registry.StatusPaused, newStatus: registry.StatusRunning,
		apply: func(ctx context.Context, r composePauser) error { return r.Unpause(ctx) },
	}
)

func runPauseTransition(ctx context.Context, out, errw io.Writer, opts *PauseOptions, t pauseTransition) int {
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
	if state.Status != t.requireOld {
		_, _ = fmt.Fprintf(errw,
			"Instance %q is %s, not %s — cannot %s it.\n",
			state.Name, state.Status, t.requireOld, t.noun)
		return exitcode.ExitUserError
	}

	_, _ = fmt.Fprintf(out, "%s Canton LocalNet %q...\n", t.verb, state.Name)

	env, envFiles, ctxErr := composeContext(state)
	if ctxErr != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not reconstruct compose context: %s\n", ctxErr)
	}

	var runner composePauser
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

	if err := t.apply(ctx, runner); err != nil {
		if ctx.Err() != nil {
			_, _ = fmt.Fprintln(errw, "Interrupted — retry once the host is idle")
			return exitcode.ExitTimeout
		}
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitRuntimeFailure
	}

	state.Status = t.newStatus
	if err := registry.Write(state); err != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not persist state: %s\n", err)
	}
	_, _ = fmt.Fprintf(out, "Canton LocalNet %q %s.\n", state.Name, t.done)
	return exitcode.ExitSuccess
}
