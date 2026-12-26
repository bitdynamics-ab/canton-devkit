package lifecycle

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
)

func ReadObservabilityState(state *registry.State) sidecars.State {
	var s sidecars.State
	if state == nil {
		return s
	}
	if p, ok := state.Ports["prometheus_ui"]; ok && p > 0 {
		s.Prometheus = true
		s.PrometheusPort = p
	}
	if p, ok := state.Ports["grafana_ui"]; ok && p > 0 {
		s.Grafana = true
		s.GrafanaPort = p
	}
	s.Shared = InstanceObservabilityEnabled(state.Name)
	return s
}

const GrafanaWithoutPrometheusWarning = "Grafana enabled without Prometheus — dashboards " +
	"will have no bundled data source. Enable Prometheus or " +
	"configure an external scrape source manually."

func SetObservability(ctx context.Context, instance string, wantProm, wantGraf bool, logw io.Writer, ready func(*registry.State) error) (sidecars.Result, error) {
	release, err := registry.Lock(instance)
	if err != nil {
		return sidecars.Result{}, &sidecars.StageError{Stage: sidecars.ErrInstanceBusy, Err: err}
	}
	defer release()

	state, err := registry.Read(instance)
	if err != nil {
		return sidecars.Result{}, &sidecars.StageError{Stage: sidecars.ErrStateRead, Err: err}
	}
	if err := ready(state); err != nil {
		return sidecars.Result{}, err
	}
	return applyObservability(ctx, state, wantProm, wantGraf, logw)
}

func applyObservability(ctx context.Context, state *registry.State, wantProm, wantGraf bool, logw io.Writer) (sidecars.Result, error) {
	cur := ReadObservabilityState(state)

	res := sidecars.Result{Prometheus: wantProm, Grafana: wantGraf}
	if wantGraf && !wantProm {
		res.Warning = GrafanaWithoutPrometheusWarning
	}

	var promPort int
	if wantProm && !cur.Prometheus {
		out, port, err := enableObservabilitySidecar(ctx, state, "prometheus", 9090, logw)
		if err != nil {
			return res, fmt.Errorf("enable prometheus: %w\noutput:\n%s", err, out)
		}
		promPort = port
	} else if !wantProm && cur.Prometheus {
		if out, err := disableObservabilitySidecar(ctx, state, "prometheus"); err != nil {
			return res, fmt.Errorf("disable prometheus: %w\noutput:\n%s", err, out)
		}
	}

	var grafPort int
	if wantGraf && !cur.Grafana {
		out, port, err := enableObservabilitySidecar(ctx, state, "grafana", 3000, logw)
		if err != nil {
			return res, fmt.Errorf("enable grafana: %w\noutput:\n%s", err, out)
		}
		grafPort = port
	} else if !wantGraf && cur.Grafana {
		if out, err := disableObservabilitySidecar(ctx, state, "grafana"); err != nil {
			return res, fmt.Errorf("disable grafana: %w\noutput:\n%s", err, out)
		}
	}

	if fresh, err := registry.Read(state.Name); err == nil {
		state = fresh
	}
	if state.Ports == nil {
		state.Ports = map[string]int{}
	}

	if wantProm {
		if promPort != 0 {
			state.Ports["prometheus_ui"] = promPort
		}
	} else {
		delete(state.Ports, "prometheus_ui")
	}
	if wantGraf {
		if grafPort != 0 {
			state.Ports["grafana_ui"] = grafPort
		}
	} else {
		delete(state.Ports, "grafana_ui")
	}

	state.Profiles = syncObservabilityProfiles(state.Profiles, wantProm, wantGraf)

	if err := registry.Write(state); err != nil {
		return res, fmt.Errorf("persist observability toggle: %w", err)
	}

	res.PrometheusPort = state.Ports["prometheus_ui"]
	res.GrafanaPort = state.Ports["grafana_ui"]
	return res, nil
}

func syncObservabilityProfiles(existing []string, prom, graf bool) []string {
	out := make([]string, 0, len(existing)+2)
	for _, p := range existing {
		switch p {
		case sidecars.ObservabilityProfile, sidecars.PrometheusProfile, sidecars.GrafanaProfile:
		default:
			out = append(out, p)
		}
	}
	if prom {
		out = append(out, sidecars.PrometheusProfile)
	}
	if graf {
		out = append(out, sidecars.GrafanaProfile)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func observabilityUpProfiles(service string) []string {
	if service == "grafana" {
		return []string{sidecars.PrometheusProfile, sidecars.GrafanaProfile}
	}
	return []string{sidecars.PrometheusProfile}
}

func observabilityUpArgs(project string, envFiles, composeFiles []string, service string) []string {
	args := []string{"compose", "-p", project}
	for _, f := range envFiles {
		args = append(args, "--env-file", f)
	}
	for _, f := range composeFiles {
		args = append(args, "-f", f)
	}
	for _, p := range observabilityUpProfiles(service) {
		args = append(args, "--profile", p)
	}
	return append(args, "up", "-d", "--no-deps", service)
}

func enableObservabilitySidecar(ctx context.Context, state *registry.State, service string, portInternal int, logw io.Writer) (string, int, error) {
	var overlayWarn bytes.Buffer
	overlay, err := MaterializeObservabilityOverlay(state.DataDir, state.ProjectDir, &overlayWarn)
	if err != nil {
		return "", 0, fmt.Errorf("materialize overlay: %w", err)
	}
	if overlayWarn.Len() > 0 && logw != nil {
		_, _ = fmt.Fprintf(logw, "observability overlay for %q: %s\n",
			state.Name, strings.TrimSpace(overlayWarn.String()))
	}
	hasOverlay := false
	for _, f := range state.ComposeFiles {
		if f == overlay {
			hasOverlay = true
			break
		}
	}
	if !hasOverlay {
		state.ComposeFiles = append(state.ComposeFiles, overlay)
	}

	uiOverrides := map[string]int{
		"APP_USER_UI_PORT":     state.Ports["app_user_ui"],
		"APP_PROVIDER_UI_PORT": state.Ports["app_provider_ui"],
		"SV_UI_PORT":           state.Ports["sv_ui"],
		"SWAGGER_UI_PORT":      state.Ports["swagger_ui"],
		"DB_PORT":              state.Ports["postgres"],
		"PROMETHEUS_HOST_PORT": existingOrZeroPort(state.Ports, "prometheus_ui"),
		"GRAFANA_HOST_PORT":    existingOrZeroPort(state.Ports, "grafana_ui"),
	}
	switch service {
	case "prometheus":
		uiOverrides["PROMETHEUS_HOST_PORT"] = 0
	case "grafana":
		uiOverrides["GRAFANA_HOST_PORT"] = 0
	}
	cenv, err := ComposeEnvForInstance(state, uiOverrides)
	if err != nil {
		return "", 0, fmt.Errorf("rebuild compose env: %w", err)
	}

	args := observabilityUpArgs(state.ComposeProject, cenv.EnvFiles, state.ComposeFiles, service)

	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = state.ProjectDir
	cmd.Env = cenv.Env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), 0, fmt.Errorf("docker compose up: %w", err)
	}

	portCmd := exec.CommandContext(ctx, "docker", "compose",
		"-p", state.ComposeProject, "port", service, strconv.Itoa(portInternal))
	portCmd.Dir = state.ProjectDir
	rawPort, perr := portCmd.CombinedOutput()
	if perr != nil {
		return string(out) + "\n" + string(rawPort), 0,
			fmt.Errorf("discover %s host port: %w", service, perr)
	}
	port := parseObservabilityHostPort(string(rawPort))
	if port == 0 {
		return string(out) + "\n" + string(rawPort), 0,
			fmt.Errorf("could not parse %s host port from %q", service, string(rawPort))
	}
	return string(out), port, nil
}

func disableObservabilitySidecar(ctx context.Context, state *registry.State, service string) (string, error) {
	stopCmd := exec.CommandContext(ctx, "docker", "compose",
		"-p", state.ComposeProject, "stop", service)
	stopCmd.Dir = state.ProjectDir
	if out, err := stopCmd.CombinedOutput(); err != nil {
		return string(out), fmt.Errorf("docker compose stop %s: %w", service, err)
	}
	rmCmd := exec.CommandContext(ctx, "docker", "compose",
		"-p", state.ComposeProject, "rm", "-f", service)
	rmCmd.Dir = state.ProjectDir
	if out, err := rmCmd.CombinedOutput(); err != nil {
		return string(out), fmt.Errorf("docker compose rm %s: %w", service, err)
	}
	return "", nil
}

func existingOrZeroPort(m map[string]int, key string) int {
	if v, ok := m[key]; ok {
		return v
	}
	return 0
}

func parseObservabilityHostPort(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	idx := strings.LastIndex(s, ":")
	if idx < 0 || idx == len(s)-1 {
		return 0
	}
	p, err := strconv.Atoi(strings.TrimSpace(s[idx+1:]))
	if err != nil {
		return 0
	}
	return p
}
