package lifecycle

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"sort"
	"strings"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

var (
	listProjectContainers = containers.List
	removeLoaders         = snapshotfile.RemoveLoaders
)

type composeRestarter interface {
	Restart(ctx context.Context, services ...string) error
	WaitForHealthy(ctx context.Context) error
	synchronizerBootstrapper
}

type RestartOptions struct {
	Name     string
	Services []string
	SkipWait bool

	NewRunner func(projectName string, composeFiles, envFiles, env []string, workDir string, logw io.Writer) composeRestarter
}

func RunRestart(ctx context.Context, out io.Writer, errw io.Writer, opts *RestartOptions) int {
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

	if err := refuseRestart(state); err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitUserError
	}
	if localnetconfig.Unapplied(state) {
		_, _ = fmt.Fprintf(errw, "%s. Run `localnet up %s` to finish it\n", notUpWithConfig(state.Name), state.Name)
		return exitcode.ExitUserError
	}

	if len(opts.Services) > 0 {
		if known, perr := listProjectContainers(ctx, state.ComposeProject); perr == nil && len(known) > 0 {
			valid := make(map[string]bool, len(known))
			for _, c := range known {
				if c.Service != "" {
					valid[c.Service] = true
				}
			}
			for _, svc := range opts.Services {
				if !valid[svc] {
					names := make([]string, 0, len(valid))
					for s := range valid {
						names = append(names, s)
					}
					sort.Strings(names)
					_, _ = fmt.Fprintf(errw,
						"unknown service %q for instance %q. Known services: %s\n",
						svc, state.Name, strings.Join(names, ", "))
					return exitcode.ExitUserError
				}
			}
		}
	}

	if _, err := removeLoaders(ctx, state.ComposeProject); err != nil {
		_, _ = fmt.Fprintf(errw, "%s\n", err)
		return exitcode.ExitRuntimeFailure
	}

	target := "instance"
	if len(opts.Services) > 0 {
		target = fmt.Sprintf("service(s) %v", opts.Services)
	}
	_, _ = fmt.Fprintf(out, "Restarting %s for Canton LocalNet %q...\n", target, state.Name)

	env, envFiles, ctxErr := composeContext(state)
	if ctxErr != nil {
		_, _ = fmt.Fprintf(errw, "Warning: could not reconstruct compose context: %s\n", ctxErr)
	}

	bootstrapOnly := bootstrapServices(state.Profiles)
	var runner composeRestarter
	if opts.NewRunner != nil {
		runner = opts.NewRunner(state.ComposeProject, state.ComposeFiles, envFiles, env, state.ProjectDir, out)
	} else {
		runner = &docker.ComposeRunner{
			ProjectName:     state.ComposeProject,
			ComposeFiles:    state.ComposeFiles,
			EnvFiles:        envFiles,
			Env:             env,
			WorkDir:         state.ProjectDir,
			LogWriter:       out,
			Profiles:        composeProfiles(state),
			OneShotServices: oneShotServicesFor(state),
			NotAwaited:      bootstrapOnly,
		}
	}

	services := opts.Services
	if len(bootstrapOnly) > 0 {
		if len(services) == 0 {
			known, lerr := listProjectContainers(ctx, state.ComposeProject)
			if lerr != nil {
				_, _ = fmt.Fprintf(errw, "Failed to list containers for %q: %s\n", state.Name, lerr)
				return exitcode.ExitRuntimeFailure
			}
			services = serviceNames(known)
		}
		services = excludeServices(services, bootstrapOnly)
	}

	if len(services) > 0 || len(opts.Services) == 0 {
		if err := runner.Restart(ctx, services...); err != nil {
			if ctx.Err() != nil {
				_, _ = fmt.Fprintln(errw, "Interrupted during docker compose restart — retry once the host is idle")
				return exitcode.ExitTimeout
			}
			_, _ = fmt.Fprintf(errw,
				"%s\nIf containers were removed, run `localnet up %s` instead.\n",
				err, state.Name)
			return exitcode.ExitRuntimeFailure
		}
	}

	if !opts.SkipWait {
		if err := runner.WaitForHealthy(ctx); err != nil {
			if ctx.Err() != nil {
				_, _ = fmt.Fprintln(errw, "Interrupted while waiting for services to become healthy")
				return exitcode.ExitTimeout
			}
			_, _ = fmt.Fprintf(errw, "Services did not become healthy after restart: %s\n", err)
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
		_, _ = fmt.Fprintf(errw, "Warning: could not persist post-restart state: %s\n", err)
	}

	_, _ = fmt.Fprintf(out, "Canton LocalNet %q restarted.\n", state.Name)
	return exitcode.ExitSuccess
}
