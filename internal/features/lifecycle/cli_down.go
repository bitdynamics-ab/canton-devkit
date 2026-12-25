package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/spf13/cobra"
)

func DownCommand() *cobra.Command {
	var (
		name         string
		force        bool
		progressMode string
	)
	cmd := &cobra.Command{
		Use:   "down [name]",
		Short: "Tear down a Canton LocalNet instance — remove containers (preserves volumes)",
		Long: `Stops the named LocalNet instance gracefully, removes its
containers, and detaches its Docker networks. Volumes and the
registry entry are preserved so a follow-up

  ` + invocation.Name() + ` localnet up <name>

resumes from the same on-disk state.

For a lighter-weight halt that keeps the containers around for a
fast restart, use ` + "`" + invocation.Name() + " localnet stop <name>`" + ` instead.

To remove docker volumes (destructive — drops all ledger state),
use ` + "`" + invocation.Name() + " localnet remove <name>`" + ` after down.

If a normal down fails (e.g. a container is unhealthy or
restart-looping after an out-of-memory kill, or the cached compose
env is broken), pass --force: it tears the instance down by Docker
project label only — bypassing the compose files/env that the
normal path needs — and SIGKILLs containers that won't stop.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := instancename.ResolveName(cmd, args)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			name = resolved
			if err := instancename.ValidateName(name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := progress.ValidateProgressMode(progressMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			prog := progress.NewProgress(progressMode, types.OperationDown, name, cmd.OutOrStdout(), cmd.ErrOrStderr())
			return exitcode.AsExitError(
				runDownCommandWithProgress(cmd.Context(), prog, downCommandOptions{Name: name, Force: force}))
		},
	}
	cmd.Flags().StringVar(&name, "name", "",
		"Identifier of the LocalNet instance to stop. Can also be passed as a positional argument.")
	cmd.Flags().BoolVar(&force, "force", false,
		"Tear down by Docker project label only — resilient to an unhealthy/wedged instance a normal down can't remove.")
	progress.AddFlag(cmd, &progressMode)
	return cmd
}

type downCommandOptions struct {
	Name  string
	Force bool
}

var (
	stopperMu sync.RWMutex
	stopperFn func(ctx context.Context, state *registry.State) error
)

func getStopper() func(ctx context.Context, state *registry.State) error {
	stopperMu.RLock()
	defer stopperMu.RUnlock()
	return stopperFn
}

func installStopper(t interface {
	Cleanup(func())
}, fn func(ctx context.Context, state *registry.State) error) {
	stopperMu.Lock()
	prev := stopperFn
	stopperFn = fn
	stopperMu.Unlock()
	t.Cleanup(func() {
		stopperMu.Lock()
		stopperFn = prev
		stopperMu.Unlock()
	})
}

func runDownCommand(ctx context.Context, out io.Writer, errw io.Writer, opts downCommandOptions) int {
	return runDownCommandWithProgress(ctx, progress.NewOperationTextProgress(out, errw), opts)
}

func runDownCommandWithProgress(ctx context.Context, prog progress.Progress, opts downCommandOptions) int {
	ctx, stopSignal := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stopSignal()
	out, errw := prog.Out(), prog.Err()
	steps := progress.NewOperationSteps(prog)
	steps.Start(progress.StepPreflight, opts.Name)

	state, err := registry.Read(opts.Name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			if delErr := registry.Delete(opts.Name); delErr != nil {
				_, _ = fmt.Fprintf(errw,
					"warning: could not scrub orphan registry entry: %s\n", delErr)
			}
			_, _ = fmt.Fprintln(out, term.Dimc(fmt.Sprintf(
				"No instance named %q is registered. Nothing to do.", opts.Name)))
			steps.Done(fmt.Sprintf("no instance named %q is registered", opts.Name))
			return exitcode.ExitSuccess
		}
		return steps.Exit(exitcode.ExitRuntimeFailure, fmt.Errorf("read registry state: %w", err))
	}

	release, err := registry.Lock(opts.Name)
	if err != nil {
		return steps.Exit(exitcode.ExitUserError, err)
	}
	defer release()

	if fresh, rerr := registry.Read(opts.Name); rerr == nil {
		state = fresh
	}
	if state.Status == registry.StatusStopped {
		_, _ = fmt.Fprintln(out, term.Dimc(fmt.Sprintf(
			"LocalNet %q is already stopped.", opts.Name)))
		steps.Done(fmt.Sprintf("LocalNet %q is already stopped", opts.Name))
		return exitcode.ExitSuccess
	}

	_, _ = fmt.Fprintln(out, term.Prompt("", "", "", fmt.Sprintf(
		invocation.Name()+" localnet down %s", opts.Name)))
	_, _ = fmt.Fprintln(out)

	if werr := MarkStatus(state, registry.StatusStopping); werr != nil {
		_, _ = fmt.Fprintf(errw, "warning: could not persist stopping state: %s\n", werr)
	}

	stop := getStopper()
	if stop == nil {
		if opts.Force {
			stop = defaultForceStop
		} else {
			stop = defaultStop
		}
	}

	start := time.Now()
	_, _ = fmt.Fprintln(out, term.Step(term.StepBusy,
		"Draining ledger", "in-flight commands", ""))

	if err := releaseSharedObservability(ctx, state); err != nil {
		_, _ = fmt.Fprintf(errw, "warning: shared observability: %s\n", err)
	}
	steps.Start(progress.StepStopServices, state.ComposeProject)
	if err := stop(ctx, state); err != nil {
		if ctx.Err() != nil {
			_, _ = fmt.Fprintln(errw, term.Errorc(
				"Interrupted during docker compose down — retry once the host is idle"))
			steps.Fail("Interrupted during docker compose down", ctx.Err())
			markStatus(state, registry.StatusPartial, errw)
			return exitcode.ExitTimeout
		}
		_, _ = fmt.Fprintf(errw, "%s\n",
			term.Step(term.StepCross, "Compose down failed", err.Error(), ""))
		steps.Fail("Compose down failed", err)
		_, _ = fmt.Fprintln(errw, term.Dimc(fmt.Sprintf(
			"Registry state preserved at %s. Re-run `localnet down %s` "+
				"once the host is healthy.",
			state.DataDir, opts.Name)))
		markStatus(state, registry.StatusFailed, errw)
		return exitcode.ExitRuntimeFailure
	}

	steps.Finish(state.ComposeProject)
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck,
		"Stopping services", state.ComposeProject, elapsedSince(start)))
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck,
		"Detaching networks · keeping volumes", "", ""))

	if werr := MarkStatus(state, registry.StatusStopped); werr != nil {
		_, _ = fmt.Fprintf(errw,
			"warning: services stopped but registry write failed: %s\n", werr)
	}

	_ = DeregisterInstanceAndTeardownIfIdle(ctx, opts.Name, io.Discard)

	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, term.Box(term.BoxBrand,
		fmt.Sprintf("%s Stopped LocalNet %s %s\n%s",
			term.Brandc("✦"),
			term.Bold("\""+opts.Name+"\""),
			term.Dimc("· state preserved."),
			term.Dimc(fmt.Sprintf("Run %s to resume, or %s to remove volumes.",
				term.Textc(fmt.Sprintf("localnet up %s", opts.Name)),
				term.Textc(fmt.Sprintf("localnet remove %s", opts.Name)))))))

	steps.Done(fmt.Sprintf("Stopped LocalNet %q; state preserved", opts.Name))
	return exitcode.ExitSuccess
}

func defaultStop(ctx context.Context, st *registry.State) error {
	ce, err := ComposeEnvForInstance(st, nil)
	if err != nil {
		return fmt.Errorf("reconstruct compose env for %q: %w", st.Name, err)
	}
	runner := &docker.ComposeRunner{
		ProjectName:  st.ComposeProject,
		ComposeFiles: st.ComposeFiles,
		WorkDir:      st.ProjectDir,
		EnvFiles:     ce.EnvFiles,
		Env:          ce.Env,
		LogWriter:    io.Discard,
		Profiles:     ComposeProfilesFor(st),
	}
	return runner.Stop(ctx, false)
}

func defaultForceStop(ctx context.Context, st *registry.State) error {
	runner := &docker.ComposeRunner{
		ProjectName: st.ComposeProject,
		LogWriter:   io.Discard,
	}
	return runner.ForceStop(ctx, false)
}

func markStatus(state *registry.State, s registry.Status, errw io.Writer) {
	if err := MarkStatus(state, s); err != nil {
		_, _ = fmt.Fprintf(errw, "warning: could not record %s state: %s\n", s, err)
	}
}

func elapsedSince(start time.Time) string {
	d := time.Since(start)
	if d < time.Second {
		return fmt.Sprintf("%.1fs", float64(d.Milliseconds())/1000)
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}
