package lifecycle

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var CantonPortInternal = map[string]int{
	"participant_ledger_app-user":     2901,
	"participant_ledger_app-provider": 3901,
	"participant_ledger_sv":           4901,

	"participant_admin_app-user":     2902,
	"participant_admin_app-provider": 3902,
	"participant_admin_sv":           4902,

	"participant_json_app-user":     2975,
	"participant_json_app-provider": 3975,
	"participant_json_sv":           4975,
}

const captureCantonPortsTimeout = 2 * time.Second

var composePortCmd = func(ctx context.Context, project, service string, internal int) ([]byte, error) {
	cmd := exec.CommandContext(ctx,
		"docker", "compose", "-p", project, "port", service, strconv.Itoa(internal))
	return cmd.Output()
}

func CaptureCantonPorts(ctx context.Context, project string) map[string]int {
	out := make(map[string]int, len(CantonPortInternal))
	for key, internal := range CantonPortInternal {
		subCtx, cancel := context.WithTimeout(ctx, captureCantonPortsTimeout)
		raw, err := composePortCmd(subCtx, project, "canton", internal)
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
