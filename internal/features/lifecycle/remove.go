package lifecycle

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"sort"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type RemoveOptions struct {
	Name        string
	All         bool
	Force       bool
	ConfirmStop func(name string) (bool, error)
	DryRun      bool

	NewRunner func(projectName string, composeFiles, envFiles, env []string, workDir string, logw io.Writer) composeDowner
}

func RunRemove(ctx context.Context, out io.Writer, errw io.Writer, opts *RemoveOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	targets, err := removeTargets(opts)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitUserError
	}
	if len(targets) == 0 {
		if opts.All {
			_, _ = fmt.Fprintln(out, "No registered instances. Nothing to remove.")
		} else {
			_, _ = fmt.Fprintf(out, "No instance named %q is registered. Nothing to remove.\n", opts.Name)
		}
		return exitcode.ExitSuccess
	}

	exit := exitcode.ExitSuccess
	removed := 0
	for _, name := range targets {
		code := removeOne(ctx, out, errw, opts, name)
		switch code {
		case exitcode.ExitSuccess:
			removed++
		case exitcode.ExitUserError:
			if exit == exitcode.ExitSuccess {
				exit = exitcode.ExitUserError
			}
		default:
			exit = code
		}
	}

	if opts.DryRun {
		_, _ = fmt.Fprintf(out, "\nDry run — nothing was removed. %d instance(s) matched.\n", len(targets))
		return exit
	}
	_, _ = fmt.Fprintf(out, "\nRemoved %d of %d instance(s).\n", removed, len(targets))
	return exit
}

func removeTargets(opts *RemoveOptions) ([]string, error) {
	if opts.All {
		idx, err := registry.ReadIndex()
		if err != nil {
			return nil, fmt.Errorf("read registry index: %w", err)
		}
		names := make([]string, 0, len(idx.Entries))
		for _, e := range idx.Entries {
			names = append(names, e.Name)
		}
		sort.Strings(names)
		return names, nil
	}
	if opts.Name == "" {
		return nil, fmt.Errorf("provide --name <instance> or --all")
	}
	if err := instancename.ValidateName(opts.Name); err != nil {
		return nil, err
	}
	return []string{opts.Name}, nil
}

type containerLister interface {
	RemainingContainers(ctx context.Context) ([]string, error)
}

func removeOne(ctx context.Context, out io.Writer, errw io.Writer, opts *RemoveOptions, name string) int {
	indexed, err := removeIndexHasEntry(name)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "%s: read registry index: %s\n", name, err)
		return exitcode.ExitRuntimeFailure
	}

	if opts.DryRun {
		return dryRunRemoveOne(ctx, out, errw, opts, name, indexed)
	}

	if !indexed {
		_, _ = fmt.Fprintf(out, "No instance named %q is registered. Nothing to remove.\n", name)
		return exitcode.ExitSuccess
	}

	release, err := registry.Lock(name)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "%s: %s\n", name, err)
		return exitcode.ExitUserError
	}
	defer release()

	state, err := registry.Read(name)
	if err == registry.ErrNotFound {
		if delErr := registry.Delete(name); delErr != nil {
			_, _ = fmt.Fprintf(errw, "%s: scrub orphan entry: %s\n", name, delErr)
			return exitcode.ExitRuntimeFailure
		}
		_, _ = fmt.Fprintf(out, "Scrubbed orphan registry entry %q.\n", name)
		return exitcode.ExitSuccess
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "%s: %s\n", unreadableStateRefusal(name), err)
		return exitcode.ExitRuntimeFailure
	}

	running, err := hasLiveContainers(ctx, state)
	if err != nil && !opts.Force {
		_, _ = fmt.Fprintf(errw, "%s\n", uncheckedRefusal(name, err))
		return exitcode.ExitUserError
	}
	if running && !opts.Force {
		if opts.ConfirmStop == nil {
			_, _ = fmt.Fprintf(errw, "%s\n", runningRefusedMessage(name))
			return exitcode.ExitUserError
		}
		ok, cerr := opts.ConfirmStop(name)
		if cerr != nil {
			_, _ = fmt.Fprintf(errw, "%s: %s\n", name, cerr)
			return exitcode.ExitUserError
		}
		if !ok {
			_, _ = fmt.Fprintf(out, "Left %q running — nothing removed.\n", name)
			return exitcode.ExitUserError
		}
	}

	env, envFiles, ctxErr := composeContext(state)
	if ctxErr != nil {
		_, _ = fmt.Fprintf(errw, "%s: Warning: could not reconstruct compose context: %s\n", name, ctxErr)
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
	if derr := runner.Stop(ctx, true); derr != nil {
		if running {
			_, _ = fmt.Fprintf(errw,
				"%s: docker compose down failed during --force remove: %s\n"+
					"Registry state preserved; retry once the host is healthy.\n",
				name, derr)
			return exitcode.ExitRuntimeFailure
		}
		if lister, ok := runner.(containerLister); ok {
			if remaining, cerr := lister.RemainingContainers(ctx); cerr == nil && len(remaining) > 0 {
				_, _ = fmt.Fprintf(errw,
					"%s: docker compose down failed and %d container(s) still exist for project %q — "+
						"registry entry preserved so they aren't orphaned. Retry once docker is healthy: %s\n",
					name, len(remaining), state.ComposeProject, derr)
				return exitcode.ExitRuntimeFailure
			}
		}
		_, _ = fmt.Fprintf(errw,
			"%s: docker compose down reported an error (continuing — "+
				"containers already gone): %s\n", name, derr)
	}

	if err := registry.Delete(name); err != nil {
		_, _ = fmt.Fprintf(errw, "%s: remove instance state: %s\n", name, err)
		return exitcode.ExitRuntimeFailure
	}

	_ = DeregisterInstanceAndTeardownIfIdle(ctx, name, io.Discard)

	_, _ = fmt.Fprintf(out, "Removed %q.\n", name)
	return exitcode.ExitSuccess
}

func hasLiveContainers(ctx context.Context, state *registry.State) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, reconcilePerInstanceTimeout)
	defer cancel()
	return liveContainersExist(ctx, state.ComposeProject, listProjectContainers)
}

func uncheckedRefusal(name string, cause error) string {
	return fmt.Sprintf(
		"%s: refusing to remove, because DevKit cannot check whether it is running: %s. "+
			"Retry once Docker answers, or pass --force to remove it anyway.",
		name, cause)
}

func runningRefusedMessage(name string) string {
	return fmt.Sprintf(
		"%s is running — refusing to remove. Run `localnet down %s` first, "+
			"or pass --force to tear it down and remove in one step.",
		name, name)
}

func removeIndexHasEntry(name string) (bool, error) {
	idx, err := registry.ReadIndex()
	if err != nil {
		return false, err
	}
	for _, e := range idx.Entries {
		if e.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func dryRunRemoveOne(ctx context.Context, out io.Writer, errw io.Writer, opts *RemoveOptions, name string, indexed bool) int {
	if !indexed {
		_, _ = fmt.Fprintf(out, "No instance named %q is registered. Nothing to remove.\n", name)
		return exitcode.ExitSuccess
	}

	state, err := registry.Read(name)
	if err == registry.ErrNotFound {
		_, _ = fmt.Fprintf(out, "would scrub orphan registry entry %q (state.json missing)\n", name)
		return exitcode.ExitSuccess
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "%s: %s\n", unreadableStateRefusal(name), err)
		return exitcode.ExitRuntimeFailure
	}

	running, err := hasLiveContainers(ctx, state)
	if err != nil && !opts.Force {
		_, _ = fmt.Fprintf(errw, "%s\n", uncheckedRefusal(name, err))
		return exitcode.ExitUserError
	}
	if running && !opts.Force && opts.ConfirmStop == nil {
		_, _ = fmt.Fprintf(errw, "%s\n", runningRefusedMessage(name))
		return exitcode.ExitUserError
	}

	extra := ""
	switch {
	case running && opts.Force:
		extra = " (running — would be torn down first)"
	case running:
		extra = " (running — would ask to tear it down first)"
	}
	_, _ = fmt.Fprintf(out,
		"would remove %q%s: state.json + data dir %s + docker resources for project %s\n",
		name, extra, state.DataDir, state.ComposeProject)
	return exitcode.ExitSuccess
}
