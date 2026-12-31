package observability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
	"github.com/spf13/cobra"
)

const observabilityToggleTimeout = 90 * time.Second

func Command(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "observability",
		Aliases: []string{"obs"},
		Short:   "Toggle the Prometheus + Grafana sidecars on a running instance",
		Long: "Enable, disable, or inspect the observability sidecars (Prometheus + Grafana) " +
			"for a registered LocalNet instance WITHOUT restarting Canton. Mirrors the " +
			"\"Enable observability now\" toggle on the Web UI Metrics screen — both surfaces " +
			"call the same shared orchestration, so the result is identical. The enabled set " +
			"is persisted, so a later `down` + `up` re-enables it automatically.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(buildObservabilityEnable(deps))
	cmd.AddCommand(buildObservabilityDisable(deps))
	cmd.AddCommand(buildObservabilityStatus(deps))
	return cmd
}

type obsComponentFlags struct {
	prometheus bool
	grafana    bool
}

func (f *obsComponentFlags) bind(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.prometheus, "prometheus", false,
		"Act on the Prometheus sidecar only (default: both Prometheus and Grafana)")
	cmd.Flags().BoolVar(&f.grafana, "grafana", false,
		"Act on the Grafana sidecar only (default: both Prometheus and Grafana)")
}

func (f *obsComponentFlags) selected() (prom, graf bool) {
	if !f.prometheus && !f.grafana {
		return true, true
	}
	return f.prometheus, f.grafana
}

func buildObservabilityEnable(deps Deps) *cobra.Command {
	var (
		name   string
		format string
		flags  obsComponentFlags
	)
	cmd := &cobra.Command{
		Use:           "enable",
		Short:         "Enable Prometheus + Grafana on a running instance",
		Long:          "Materializes the observability overlay and brings up the sidecars under their compose profiles, then prints the discovered Grafana / Prometheus URLs. Requires the instance to be running. Use --prometheus or --grafana to enable just one side.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			prom, graf := flags.selected()
			return runObservabilityToggle(cmd, deps, name, format, prom, graf)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance to enable observability on (defaults to the only registered instance)")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text or json")
	flags.bind(cmd)
	return cmd
}

func buildObservabilityDisable(deps Deps) *cobra.Command {
	var (
		name   string
		format string
		flags  obsComponentFlags
	)
	cmd := &cobra.Command{
		Use:           "disable",
		Short:         "Disable Prometheus + Grafana on a running instance",
		Long:          "Stops and removes the observability sidecars (Canton + Splice are untouched) and clears their recorded ports. Use --prometheus or --grafana to disable just one side; with neither flag both are turned off.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			selProm, selGraf := flags.selected()
			state, err := resolveMetricsInstance(name)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			cur := deps.ReadObservabilityState(state)
			wantProm := cur.Prometheus && !selProm
			wantGraf := cur.Grafana && !selGraf
			return runObservabilityToggleResolved(cmd, deps, state, format, wantProm, wantGraf)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance to disable observability on (defaults to the only registered instance)")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text or json")
	flags.bind(cmd)
	return cmd
}

func buildObservabilityStatus(deps Deps) *cobra.Command {
	var (
		name   string
		format string
	)
	cmd := &cobra.Command{
		Use:           "status",
		Short:         "Show whether observability is enabled for an instance",
		Long:          "Read-only report of which observability sidecars are running for the instance, plus the Prometheus / Grafana URLs. Works on a stopped instance (reports the persisted state).",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := outputformat.ValidateFormat(format, "text", "json"); err != nil {
				return err
			}
			state, err := resolveMetricsInstance(name)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			cur := deps.ReadObservabilityState(state)
			if format == "json" {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(observabilityStatusJSON(cmd.Context(), deps, state, cur))
			}
			renderObservabilityStatus(cmd.Context(), deps, cmd.OutOrStdout(), state, cur)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance to inspect (defaults to the only registered instance)")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

func runObservabilityToggle(cmd *cobra.Command, deps Deps, name, format string, wantProm, wantGraf bool) error {
	state, err := resolveMetricsInstance(name)
	if err != nil {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
		return exitcode.AsExitError(exitcode.ExitUserError)
	}
	return runObservabilityToggleResolved(cmd, deps, state, format, wantProm, wantGraf)
}

func runObservabilityToggleResolved(cmd *cobra.Command, deps Deps, state *registry.State, format string, wantProm, wantGraf bool) error {
	if err := outputformat.ValidateFormat(format, "text", "json"); err != nil {
		return err
	}
	live, err := deps.LiveState(cmd.Context(), state.Name)
	if err != nil {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "cannot check whether the instance is running: "+err.Error())
		return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
	}
	if live.Status != registry.StatusRunning {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
			"instance %q is not running (status=%s) — bring it up first with "+
				"`"+invocation.Name()+" localnet up %s` (the observability profile is re-enabled automatically once it has been set once)\n",
			state.Name, live.Status, state.Name)
		return exitcode.AsExitError(exitcode.ExitUserError)
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), observabilityToggleTimeout)
	defer cancel()

	res, err := deps.SetObservability(ctx, state.Name, wantProm, wantGraf, cmd.ErrOrStderr(), func(fresh *registry.State) error {
		state = fresh
		return nil
	})
	switch {
	case errors.Is(err, sidecars.ErrInstanceBusy):
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
			"instance %q is busy — another operation holds the lock; retry once it finishes\n", state.Name)
		return exitcode.AsExitError(exitcode.ExitUserError)
	case errors.Is(err, sidecars.ErrStateRead):
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "re-read state: "+err.Error())
		return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
	case err != nil:
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "observability toggle failed: "+err.Error())
		return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
	}

	if format == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"instance":      state.Name,
			"prometheus":    res.Prometheus,
			"grafana":       res.Grafana,
			"prometheus_ui": res.PrometheusPort,
			"grafana_ui":    res.GrafanaPort,
			"warning":       res.Warning,
		})
	}
	renderObservabilityResult(cmd.OutOrStdout(), state.Name, res)
	return nil
}

func observabilityStatusJSON(ctx context.Context, deps Deps, state *registry.State, cur sidecars.State) map[string]any {
	return map[string]any{
		"instance":      state.Name,
		"status":        string(state.Status),
		"prometheus":    cur.Prometheus,
		"grafana":       cur.Grafana,
		"prometheus_ui": cur.PrometheusPort,
		"grafana_ui":    cur.GrafanaPort,
		"shared":        cur.Shared,
		"grafana_url":   grafanaURLFor(ctx, deps, state),
	}
}

func renderObservabilityResult(out io.Writer, instance string, res sidecars.Result) {
	rows := []string{
		term.KV("Prometheus", onOff(res.Prometheus), 14),
		term.KV("Grafana", onOff(res.Grafana), 14),
	}
	if res.GrafanaPort != 0 {
		rows = append(rows, term.KV("Grafana URL",
			fmt.Sprintf("http://localhost:%d/d/%s", res.GrafanaPort, grafanaDashboardUID), 14))
	}
	if res.PrometheusPort != 0 {
		rows = append(rows, term.KV("Prometheus URL",
			fmt.Sprintf("http://localhost:%d", res.PrometheusPort), 14))
	}
	body := strings.Join(rows, "\n")
	_, _ = fmt.Fprintln(out, term.Section("observability · "+instance, "applied", body, 0))
	if res.Warning != "" {
		_, _ = fmt.Fprintln(out, term.Warnc("warning: "+res.Warning))
	}
}

func renderObservabilityStatus(ctx context.Context, deps Deps, out io.Writer, state *registry.State, cur sidecars.State) {
	rows := []string{
		term.KV("Instance status", string(state.Status), 16),
		term.KV("Prometheus", onOff(cur.Prometheus), 16),
		term.KV("Grafana", onOff(cur.Grafana), 16),
		term.KV("Shared stack", sharedLabel(cur.Shared), 16),
	}
	if url := grafanaURLFor(ctx, deps, state); url != "" {
		rows = append(rows, term.KV("Grafana URL", url, 16))
	}
	if cur.PrometheusPort != 0 {
		rows = append(rows, term.KV("Prometheus URL",
			fmt.Sprintf("http://localhost:%d", cur.PrometheusPort), 16))
	}
	if !cur.Prometheus && !cur.Grafana && !cur.Shared {
		rows = append(rows, "",
			term.Dimc("enable with `"+invocation.Name()+" localnet observability enable --name "+state.Name+"`"))
	}
	body := strings.Join(rows, "\n")
	_, _ = fmt.Fprintln(out, term.Section("observability · "+state.Name, "status", body, 0))
}

func onOff(b bool) string {
	if b {
		return term.Successc("on")
	}
	return term.Dimc("off")
}

func sharedLabel(b bool) string {
	if b {
		return term.Successc("registered")
	}
	return term.Dimc("—")
}
