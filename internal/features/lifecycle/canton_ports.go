package lifecycle

import (
	"context"
	"fmt"
	"maps"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func cantonParticipantPorts(ps []registry.Participant) map[string]int {
	out := make(map[string]int, len(ps)*len(registry.PublishedParticipantAPIs()))
	for _, p := range ps {
		for _, api := range registry.PublishedParticipantAPIs() {
			if internal := p.InternalPorts[api]; internal > 0 {
				out[registry.ParticipantPortKey(api, p.Name)] = internal
			}
		}
	}
	return out
}

const captureCantonPortsTimeout = 2 * time.Second

var composePortCmd = func(ctx context.Context, project, service string, internal int) ([]byte, error) {
	cmd := exec.CommandContext(ctx,
		"docker", "compose", "-p", project, "port", service, strconv.Itoa(internal))
	return cmd.Output()
}

func CaptureCantonPorts(ctx context.Context, project string, ps []registry.Participant) map[string]int {
	return captureServicePorts(ctx, project, "canton", cantonParticipantPorts(ps))
}

func CaptureInstancePorts(ctx context.Context, state *registry.State) map[string]int {
	ps := participants.List(state)
	out := CaptureCantonPorts(ctx, state.ComposeProject, ps)
	maps.Copy(out, CaptureMetricsPorts(ctx, state.ComposeProject))
	if localnetconfig.FromFile(state) {
		maps.Copy(out, captureServicePorts(ctx, state.ComposeProject, "splice", validatorPorts(ps)))
	}
	return out
}

func validatorPorts(ps []registry.Participant) map[string]int {
	out := make(map[string]int, len(ps))
	for _, p := range ps {
		if internal := p.InternalPorts[registry.PortValidatorAdmin]; internal > 0 {
			out[registry.ParticipantPortKey(registry.PortValidatorAdmin, p.Name)] = internal
		}
	}
	return out
}

func captureServicePorts(ctx context.Context, project, service string, internalPorts map[string]int) map[string]int {
	out := make(map[string]int, len(internalPorts))
	for key, internal := range internalPorts {
		subCtx, cancel := context.WithTimeout(ctx, captureCantonPortsTimeout)
		raw, err := composePortCmd(subCtx, project, service, internal)
		cancel()
		if err != nil {
			continue
		}
		host, err := parseComposePortLine(string(raw))
		if err != nil {
			continue
		}
		out[key] = host
	}
	return out
}

func CaptureMetricsPorts(ctx context.Context, project string) map[string]int {
	out := make(map[string]int, 2)
	for _, svc := range []struct{ service, key string }{
		{"canton", PortCantonMetrics},
		{"splice", PortSpliceMetrics},
	} {
		subCtx, cancel := context.WithTimeout(ctx, captureCantonPortsTimeout)
		raw, err := composePortCmd(subCtx, project, svc.service, 10013)
		cancel()
		if err != nil {
			continue
		}
		host, err := parseComposePortLine(string(raw))
		if err != nil {
			continue
		}
		out[svc.key] = host
	}
	return out
}

func parseComposePortLine(out string) (int, error) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		_, portStr, err := net.SplitHostPort(line)
		if err != nil {
			continue
		}
		p, err := strconv.Atoi(portStr)
		if err != nil || p <= 0 || p > 65535 {
			continue
		}
		return p, nil
	}
	return 0, fmt.Errorf("no valid host:port line in compose port output: %q", out)
}
