package lifecycle

import (
	"context"
	"os/exec"
	"strconv"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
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
	internalPorts := cantonParticipantPorts(ps)
	out := make(map[string]int, len(internalPorts))
	for key, internal := range internalPorts {
		subCtx, cancel := context.WithTimeout(ctx, captureCantonPortsTimeout)
		raw, err := composePortCmd(subCtx, project, "canton", internal)
		cancel()
		if err != nil {
			continue
		}
		host, err := containers.ParsePublishedPort(string(raw))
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
		host, err := containers.ParsePublishedPort(string(raw))
		if err != nil {
			continue
		}
		out[svc.key] = host
	}
	return out
}
