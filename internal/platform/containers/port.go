package containers

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
)

func PublishedPort(ctx context.Context, project, service string, internal int) (int, error) {
	out, err := exec.CommandContext(ctx, "docker", "compose", "-p", project, "port", service, strconv.Itoa(internal)).Output()
	if err != nil {
		return 0, fmt.Errorf("docker compose port %s %d: %w", service, internal, err)
	}
	return ParsePublishedPort(string(out))
}

func ParsePublishedPort(out string) (int, error) {
	for _, line := range strings.Split(out, "\n") {
		_, port, err := net.SplitHostPort(strings.TrimSpace(line))
		if err != nil {
			continue
		}
		if p, err := strconv.Atoi(port); err == nil && p > 0 && p <= 65535 {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no valid host:port line in compose port output: %q", out)
}
