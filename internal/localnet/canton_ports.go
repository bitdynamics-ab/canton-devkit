package localnet

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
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

// composePortCmd is the test seam — production routes through
// exec.CommandContext; tests inject a deterministic stub.
var composePortCmd = func(ctx context.Context, project, service string, internal int) ([]byte, error) {
	cmd := exec.CommandContext(ctx,
		"docker", "compose", "-p", project, "port", service, strconv.Itoa(internal))
	return cmd.Output()
}

func CaptureCantonPorts(ctx context.Context, project string, ps []registry.Participant) map[string]int {
	return captureServicePorts(ctx, project, "canton", cantonParticipantPorts(ps))
}

func CaptureValidatorPorts(ctx context.Context, project string, ps []registry.Participant) map[string]int {
	internal := map[string]int{}
	for _, p := range ps {
		if port := p.InternalPorts[registry.PortValidatorAdmin]; port > 0 {
			internal[registry.ParticipantPortKey(registry.PortValidatorAdmin, p.Name)] = port
		}
	}
	return captureServicePorts(ctx, project, "splice", internal)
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
			// compose port can emit an empty line when the service has
			// no published port here — treat as unknown, like an error.
			continue
		}
		out[key] = host
	}
	return out
}

// CaptureMetricsPorts discovers the loopback host ports for the canton
// and splice :10013 Prometheus-reporter endpoints, keyed as
// PortCantonMetrics / PortSpliceMetrics. The shared host-level Prometheus
// scrapes these via host.docker.internal:<port>. An absent key
// means the instance didn't publish :10013 (e.g. an older bring-up that
// predates the publish) — the caller registers whatever was found.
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

// parseComposePortLine extracts the host port from a `docker compose
// port` output line. The CLI emits one of:
//
//	"0.0.0.0:53020\n"
//	"[::]:53020\n"
//	"127.0.0.1:53020\n"
//
// or — depending on Docker / compose version and dual-stack listening —
// MULTIPLE lines (IPv4 + IPv6). We take the first non-empty line, ignore
// the host (we always serve loopback locally), and parse the port.
func parseComposePortLine(out string) (int, error) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// SplitHostPort handles both "host:port" and "[::]:port" cleanly.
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
