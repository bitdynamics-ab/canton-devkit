package lifecycle

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type LogsOptions struct {
	Name     string
	Services []string
	Follow   bool
	Tail     string
	Since    string

	RunFn func(ctx context.Context, args []string, dir string, env []string, out io.Writer, errw io.Writer) error
}

func RunLogs(ctx context.Context, out io.Writer, errw io.Writer, opts *LogsOptions) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	state, err := registry.Read(opts.Name)
	if err == registry.ErrNotFound {
		_, _ = fmt.Fprintf(errw, "No instance named %q is registered.\n", opts.Name)
		return exitcode.ExitUserError
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "Failed to read state: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}

	args := []string{"compose", "-p", state.ComposeProject}
	args = append(args, "logs")
	if opts.Follow {
		args = append(args, "--follow")
	}
	if opts.Tail != "" {
		args = append(args, "--tail", opts.Tail)
	}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	args = append(args, opts.Services...)

	run := opts.RunFn
	if run == nil {
		run = runDockerLogs
	}
	if err := run(ctx, args, "", nil, out, errw); err != nil {
		if ctx.Err() != nil {
			return exitcode.ExitSuccess
		}
		_, _ = fmt.Fprintf(errw, "docker compose logs: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}
	return exitcode.ExitSuccess
}

func runDockerLogs(ctx context.Context, args []string, dir string, env []string, out io.Writer, errw io.Writer) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = out
	cmd.Stderr = errw
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	return cmd.Run()
}
