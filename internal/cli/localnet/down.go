package localnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
	"github.com/spf13/cobra"
)

// buildDown wires `dpm localnet down <inst>`. The state
// machine it drives:
//
//	docker compose down → NO --volumes (preserves state)
//	StatusRunning → StatusStopping (BEFORE compose call)
//	  └─ compose ok → StatusStopped (registry entry preserved for `remove`)
//	  └─ compose err → StatusFailed (preserved for retry) exit 4
//	  └─ interrupted → StatusPartial (compose may still be in flight) exit 3
//
// The transitional StatusStopping is critical: if we SIGKILL during
// compose-down without it, `localnet status` keeps reporting
// `running` while containers are partially gone.
func buildDown() *cobra.Command {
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

  dpm localnet up <name>

resumes from the same on-disk state.

For a lighter-weight halt that keeps the containers around for a
fast restart, use ` + "`dpm localnet stop <name>`" + ` instead.

To remove docker volumes (destructive — drops all ledger state),
use ` + "`dpm localnet remove <name>`" + ` after down.

If a normal down fails (e.g. a container is unhealthy or
restart-looping after an out-of-memory kill, or the cached compose
env is broken), pass --force: it tears the instance down by Docker
project label only — bypassing the compose files/env that the
normal path needs — and SIGKILLs containers that won't stop.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := resolveName(cmd, args)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			name = resolved
			if err := localnet.ValidateName(name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if err := localnet.ValidateProgressMode(progressMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			prog := localnet.NewProgress(progressMode, types.OperationDown, name, cmd.OutOrStdout(), cmd.ErrOrStderr())
			return localnet.AsExitError(
				RunDownWithProgress(cmd.Context(), prog, DownOptions{Name: name, Force: force}))
		},
	}
	cmd.Flags().StringVar(&name, "name", "",
		"Identifier of the LocalNet instance to stop. Can also be passed as a positional argument.")
	cmd.Flags().BoolVar(&force, "force", false,
		"Tear down by Docker project label only — resilient to an unhealthy/wedged instance a normal down can't remove.")
	addProgressFlag(cmd, &progressMode)
	return cmd
}

// DownOptions carries the `localnet down` flags into RunDown. A
// stable shape so the Web UI handler (POST /api/instances/:name/down)
// can pass the same parameter.
type DownOptions struct {
	Name string
	// Force tears the instance down by Docker project label only,
	// bypassing the compose files/env the normal path needs — for
	// unsticking an instance a normal down can't remove (unhealthy,
	// OOM-restarting, or with a broken/missing compose env).
	Force bool
}

// stopperFn is the seam tests use to bypass docker; nil (production)
// means "build a real docker.ComposeRunner". It is a package var
// rather than a RunDown parameter because the Web UI handler calls
// RunDown too, and RunDown is reachable from concurrent goroutines
// (one per HTTP request) — so reads go through stopperMu. Tests must
// swap it via installStopper, which honours the mutex and restores
// on t.Cleanup.
var (
	stopperMu sync.RWMutex
	stopperFn func(ctx context.Context, state *registry.State) error
)

// getStopper returns the active stopper under the read lock.
func getStopper() func(ctx context.Context, state *registry.State) error {
	stopperMu.RLock()
	defer stopperMu.RUnlock()
	return stopperFn
}

// installStopper swaps stopperFn under the write lock and restores
// it via t.Cleanup. Tests MUST use this rather than assigning
// stopperFn directly so the mutex contract holds.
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

// RunDown is exported so the Web UI handler can call the same code
// path without forking the implementation.
func RunDown(ctx context.Context, out io.Writer, errw io.Writer, opts DownOptions) int {
	return RunDownWithProgress(ctx, localnet.NewOperationTextProgress(out, errw), opts)
}

func RunDownWithProgress(ctx context.Context, prog localnet.Progress, opts DownOptions) int {
	ctx, stopSignal := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stopSignal()
	out, errw := prog.Out(), prog.Err()
	steps := localnet.NewOperationSteps(prog)
	steps.Start(localnet.StepPreflight, opts.Name)

	state, err := registry.Read(opts.Name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			// A missing entry is the no-op idempotent case for
			// scripts. We also scrub any orphan index row
			// defensively.
			if delErr := registry.Delete(opts.Name); delErr != nil {
				_, _ = fmt.Fprintf(errw,
					"warning: could not scrub orphan registry entry: %s\n", delErr)
			}
			_, _ = fmt.Fprintln(out, term.Dimc(fmt.Sprintf(
				"No instance named %q is registered. Nothing to do.", opts.Name)))
			steps.Done(fmt.Sprintf("no instance named %q is registered", opts.Name))
			return localnet.ExitSuccess
		}
		return steps.Exit(localnet.ExitRuntimeFailure, fmt.Errorf("read registry state: %w", err))
	}

	// Branching on status before locking would race a concurrent
	// `down` (or Web UI POST), so: lock first, re-read inside the
	// critical section, branch on the authoritative state. The early
	// Read above exists only for the friendly ErrNotFound message.
	release, err := registry.Lock(opts.Name)
	if err != nil {
		return steps.Exit(localnet.ExitUserError, err)
	}
	defer release()

	// Re-read under the lock — between the pre-lock Read above
	// and now, a concurrent writer may have changed status.
	if fresh, rerr := registry.Read(opts.Name); rerr == nil {
		state = fresh
	}
	if state.Status == registry.StatusStopped {
		_, _ = fmt.Fprintln(out, term.Dimc(fmt.Sprintf(
			"LocalNet %q is already stopped.", opts.Name)))
		steps.Done(fmt.Sprintf("LocalNet %q is already stopped", opts.Name))
		return localnet.ExitSuccess
	}

	_, _ = fmt.Fprintln(out, term.Prompt("", "", "", fmt.Sprintf(
		"dpm localnet down %s", opts.Name)))
	_, _ = fmt.Fprintln(out)

	// Persist transitional state BEFORE compose. If we crash or
	// SIGKILL mid-teardown without this, `localnet status` keeps
	// reporting "running" while containers are partially down. A
	// write failure here is non-fatal.
	state.Status = registry.StatusStopping
	if werr := registry.Write(state); werr != nil {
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

	steps.Start(localnet.StepStopServices, state.ComposeProject)
	if err := stop(ctx, state); err != nil {
		// Interrupted (ctx.Err() != nil) → exit 3, status partial:
		// compose may still be running on the host. Genuine compose
		// failure → exit 4, status failed: registry entry + data dir
		// preserved so the user can retry.
		if ctx.Err() != nil {
			_, _ = fmt.Fprintln(errw, term.Errorc(
				"Interrupted during docker compose down — retry once the host is idle"))
			steps.Fail("Interrupted during docker compose down", ctx.Err())
			markStatus(state, registry.StatusPartial, errw)
			return localnet.ExitTimeout
		}
		_, _ = fmt.Fprintf(errw, "%s\n",
			term.Step(term.StepCross, "Compose down failed", err.Error(), ""))
		steps.Fail("Compose down failed", err)
		_, _ = fmt.Fprintln(errw, term.Dimc(fmt.Sprintf(
			"Registry state preserved at %s. Re-run `localnet down %s` "+
				"once the host is healthy.",
			state.DataDir, opts.Name)))
		markStatus(state, registry.StatusFailed, errw)
		return localnet.ExitRuntimeFailure
	}

	steps.Finish(state.ComposeProject)
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck,
		"Stopping services", state.ComposeProject, elapsedSince(start)))
	_, _ = fmt.Fprintln(out, term.Step(term.StepCheck,
		"Detaching networks · keeping volumes", "", ""))

	// Preserve the registry entry with status=stopped so that a
	// subsequent `localnet remove` can discover the compose project
	// and remove Docker volumes.
	state.Status = registry.StatusStopped
	if werr := registry.Write(state); werr != nil {
		_, _ = fmt.Fprintf(errw,
			"warning: services stopped but registry write failed: %s\n", werr)
	}

	// Deregister from the shared observability stack; tear it down
	// if no instance still references it — atomically under the
	// shared-stack lock so a concurrent `up` can't race the teardown.
	_ = localnet.DeregisterInstanceAndTeardownIfIdle(ctx, opts.Name, io.Discard)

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
	return localnet.ExitSuccess
}

// defaultStop is the production implementation that drives docker
// compose. Extracted so tests can swap stopperFn without exec'ing
// docker, and to keep RunDown's main path readable.
func defaultStop(ctx context.Context, st *registry.State) error {
	ce, err := localnet.ComposeEnvForInstance(st, nil)
	if err != nil {
		return fmt.Errorf("reconstruct compose env for %q: %w", st.Name, err)
	}
	runner := &docker.ComposeRunner{
		ProjectName:  st.ComposeProject,
		ComposeFiles: st.ComposeFiles,
		WorkDir:      st.ProjectDir,
		EnvFiles:     ce.EnvFiles,
		Env:          ce.Env,
		LogWriter:    io.Discard, // compose's logs are noisy; Step rows tell the user what's happening
		// Replay the up-time --profile set so `compose -f down` reaches
		// every profile-gated Splice service instead of skipping them all
		// and reporting a false success (down --force uses the label-only
		// ForceStop path, which is profile-agnostic).
		Profiles: localnet.ComposeProfilesFor(st),
	}
	return runner.Stop(ctx, false)
}

// defaultForceStop is the production stopper for `down --force`. It needs
// only the project name — ForceStop tears down by Docker project label
// without the -f compose files / env, so it works even when those are
// broken or a container is wedged.
func defaultForceStop(ctx context.Context, st *registry.State) error {
	runner := &docker.ComposeRunner{
		ProjectName: st.ComposeProject,
		LogWriter:   io.Discard,
	}
	return runner.ForceStop(ctx, false)
}

// markStatus persists `s` for `state`. A write failure is soft —
// compose may have already done its job and the user's containers
// state on disk is authoritative; we just couldn't record it.
func markStatus(state *registry.State, s registry.Status, errw io.Writer) {
	state.Status = s
	if err := registry.Write(state); err != nil {
		_, _ = fmt.Fprintf(errw, "warning: could not record %s state: %s\n", s, err)
	}
}

// elapsedSince formats a duration as the short "0.2s" / "1.4s" form
// the Step rows use. One decimal place for sub-second so fast
// operations don't render as "0s".
func elapsedSince(start time.Time) string {
	d := time.Since(start)
	if d < time.Second {
		return fmt.Sprintf("%.1fs", float64(d.Milliseconds())/1000)
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}
