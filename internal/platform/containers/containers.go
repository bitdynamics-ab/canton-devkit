package containers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type Info struct {
	Name     string `json:"name"`
	Service  string `json:"service"`
	State    string `json:"state"`
	Health   string `json:"health,omitempty"`
	Status   string `json:"status"`
	Image    string `json:"image,omitempty"`
	ExitCode int    `json:"exit_code"`
}

func List(ctx context.Context, project string) ([]Info, error) {
	cmd := exec.CommandContext(ctx,
		"docker", "compose", "-p", project,
		"ps", "--all", "--format", "json")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker compose ps: %w", err)
	}
	return parseList(out)
}

func parseList(out []byte) ([]Info, error) {
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}

	trimmed := bytes.TrimLeft(out, " \t\r\n")
	infos := []Info{}
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []dockerComposePsEntry
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, fmt.Errorf("parse compose ps JSON array: %w", err)
		}
		for _, e := range arr {
			if e.Service == "" || e.State == "" {
				return nil, fmt.Errorf("missing service or state in compose ps row")
			}
			infos = append(infos, Info(e))
		}
		return infos, nil
	}
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var e dockerComposePsEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("parse compose ps NDJSON: %w", err)
		}
		if e.Service == "" || e.State == "" {
			return nil, fmt.Errorf("missing service or state in compose ps row")
		}
		infos = append(infos, Info(e))
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan compose ps NDJSON: %w", err)
	}
	return infos, nil
}

func BelongsToProject(ctx context.Context, project, container string) error {
	infos, err := List(ctx, project)
	if err != nil {
		return err
	}
	for _, c := range infos {
		if c.Name == container {
			return nil
		}
	}
	return fmt.Errorf("%w: container %q not in compose project %q",
		ErrContainerNotInProject, container, project)
}

var ErrContainerNotInProject = errors.New("container not in project")

type LogsOptions struct {
	Tail  int
	Since string
}

func Logs(ctx context.Context, container string, opts LogsOptions) (string, error) {
	tail := opts.Tail
	if tail == 0 {
		tail = 200
	}
	if tail < 10 {
		tail = 10
	}
	if tail > 2000 {
		tail = 2000
	}

	args := []string{"logs", "--tail", strconv.Itoa(tail)}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	args = append(args, container)

	cmd := exec.CommandContext(ctx, "docker", args...)
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	runErr := cmd.Run()
	out := combined.String()
	if runErr != nil && out == "" {
		return "", fmt.Errorf("docker logs %s: %w", container, runErr)
	}
	if runErr != nil {
		return out, fmt.Errorf("docker logs %s (partial output): %w", container, runErr)
	}
	return out, nil
}

func Restart(ctx context.Context, container string) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "docker", "restart", container)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		cause := strings.TrimSpace(stderr.String())
		if cause == "" {
			cause = err.Error()
		}
		return fmt.Errorf("docker restart %s: %s", container, firstLine(cause))
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

type dockerComposePsEntry struct {
	Name     string `json:"Name"`
	Service  string `json:"Service"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	Status   string `json:"Status"`
	Image    string `json:"Image"`
	ExitCode int    `json:"ExitCode"`
}
