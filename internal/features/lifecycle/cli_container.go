package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/spf13/cobra"
)

func ContainerCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "container",
		Short:         "Operate on individual containers within an instance",
		Long:          "Per-container actions (list, restart, logs) for a registered LocalNet instance. Mirrors the Container Health panel in the Web UI.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(buildContainerList())
	cmd.AddCommand(buildContainerRestart())
	cmd.AddCommand(buildContainerLogs())
	return cmd
}

var validServiceArg = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,127}$`)

func buildContainerList() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:           "list <instance>",
		Aliases:       []string{"ls", "ps"},
		Short:         "List containers for an instance with state + health",
		Long:          "Lists each container in the instance's compose project with its state, healthcheck verdict, and the raw docker status line. Mirrors the Container Health panel in the Web UI. Output styled to match the JSX mockup's Section + glyph-prefixed row format.",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := outputformat.ValidateFormat(format, "text", "json"); err != nil {
				return err
			}
			state, err := instancename.ResolveInstance(args[0])
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			health, err := containersList(ctx, state.ComposeProject)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(),
					"docker probe failed: "+err.Error())
				return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
			}
			annotateOneShots(health, state)
			out := cmd.OutOrStdout()
			if format == "json" {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{
					"instance":   args[0],
					"project":    state.ComposeProject,
					"containers": health,
				})
			}
			if len(health) == 0 {
				_, _ = fmt.Fprintln(out, term.Dimc(
					"no containers — the compose project may have been torn down"))
				return nil
			}
			renderContainerSection(out, args[0], state.ComposeProject, health)
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

func renderContainerSection(out io.Writer, instance, project string, health []ContainerHealth) {
	var body strings.Builder
	for _, c := range health {
		body.WriteString(renderContainerRow(c))
		body.WriteString("\n")
	}
	right := fmt.Sprintf("project %s · %d containers", project, len(health))
	_, _ = fmt.Fprintln(out, term.Section(
		"containers · "+instance,
		right,
		strings.TrimRight(body.String(), "\n"),
		0,
	))
}

func renderContainerRow(c ContainerHealth) string {
	glyph := containerGlyph(c)
	service := c.Service
	if len(service) > 28 {
		service = service[:25] + "..."
	}
	state := c.State
	if c.Health != "" {
		state = c.State + " · " + c.Health
	}
	if c.Verdict == docker.VerdictCompleted {
		state = stateCompleted
	}
	return fmt.Sprintf("%s  %-28s  %-22s  %s",
		glyph, service, state, term.Dimc(c.Status))
}

func containerGlyph(c ContainerHealth) string {
	if c.Verdict == docker.VerdictCompleted {
		return term.Successc("✓")
	}
	switch c.State {
	case "restarting":
		return term.Warnc("↻")
	case "dead", "exited":
		return term.Errorc("✕")
	case "paused":
		return term.Dimc("⏸")
	}
	switch c.Health {
	case "unhealthy":
		return term.Errorc("⊗")
	case "starting":
		return term.Brandc("●")
	case "healthy":
		return term.Successc("✓")
	}
	if c.State == "running" {
		return term.Successc("●")
	}
	return term.Dimc("·")
}

func buildContainerRestart() *cobra.Command {
	return &cobra.Command{
		Use:           "restart <instance> <service>",
		Short:         "Restart a single container within an instance",
		Long:          "Runs `docker restart` against one container. Other containers stay up. Defence-in-depth: the named container must belong to the instance's compose project (rejects arbitrary host containers).",
		Args:          cobra.ExactArgs(2),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			state, err := instancename.ResolveInstance(args[0])
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := refuseContainerRestart(state); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			serviceOrContainer := args[1]
			if !validServiceArg.MatchString(serviceOrContainer) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(),
					"invalid container/service name (alphanumeric + . _ - only)")
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			containerName, err := resolveContainerName(ctx, state.ComposeProject, serviceOrContainer)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			restartCtx, cancelR := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancelR()
			if err := containers.Restart(restartCtx, containerName); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), term.Step(term.StepCheck,
				"restarted "+containerName, "", ""))
			return nil
		},
	}
}

func buildContainerLogs() *cobra.Command {
	var (
		tail  int
		since string
	)
	cmd := &cobra.Command{
		Use:           "logs <instance> <service>",
		Short:         "Tail logs for one container within an instance",
		Long:          "Returns the last N lines of one container's combined stdout+stderr. Accepts a short service name (e.g. `splice`) or the full container name (e.g. `pr432-splice`).",
		Args:          cobra.ExactArgs(2),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			state, err := instancename.ResolveInstance(args[0])
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			serviceOrContainer := args[1]
			if !validServiceArg.MatchString(serviceOrContainer) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(),
					"invalid container/service name (alphanumeric + . _ - only)")
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			containerName, err := resolveContainerName(ctx, state.ComposeProject, serviceOrContainer)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			logsCtx, cancelL := context.WithTimeout(cmd.Context(), 15*time.Second)
			defer cancelL()
			body, err := containers.Logs(logsCtx, containerName, containers.LogsOptions{
				Tail:  tail,
				Since: since,
			})
			if body != "" {
				_, _ = fmt.Fprint(cmd.OutOrStdout(), body)
				if len(body) > 0 && body[len(body)-1] != '\n' {
					_, _ = fmt.Fprintln(cmd.OutOrStdout())
				}
			}
			if err != nil && body == "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&tail, "tail", 200, "Number of lines to show from the end (10-2000)")
	cmd.Flags().StringVar(&since, "since", "", "Show logs since duration, e.g. 5m, 30s, 2h")
	return cmd
}

func resolveContainerName(ctx context.Context, project, serviceOrContainer string) (string, error) {
	infos, err := containers.List(ctx, project)
	if err != nil {
		return "", fmt.Errorf("docker probe failed: %w", err)
	}
	for _, c := range infos {
		if c.Name == serviceOrContainer || c.Service == serviceOrContainer {
			return c.Name, nil
		}
	}
	known := make([]string, 0, len(infos))
	for _, c := range infos {
		known = append(known, c.Service)
	}
	return "", fmt.Errorf("no container %q in project %q (known services: %v)",
		serviceOrContainer, project, known)
}
