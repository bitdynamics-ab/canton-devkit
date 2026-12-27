package docker

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

const preflightCheckTimeout = 10 * time.Second

const (
	DefaultMinDiskBytes   uint64 = 10_000_000_000
	DefaultMinMemoryBytes uint64 = 4_000_000_000
)

type Status int

const (
	StatusOK Status = iota
	StatusWarn
	StatusFail
	StatusSkipped
)

func (s Status) String() string {
	switch s {
	case StatusOK:
		return "OK"
	case StatusWarn:
		return "WARN"
	case StatusFail:
		return "FAIL"
	case StatusSkipped:
		return "SKIP"
	}
	return "?"
}

type CheckResult struct {
	Name        types.CheckName
	Status      Status
	Detail      string
	Remediation string
}

type Report struct {
	Results        []CheckResult
	DockerVersion  string
	ComposeVersion string
	DockerEngine   string
}

func (r *Report) OK() bool {
	for _, c := range r.Results {
		if c.Status == StatusFail {
			return false
		}
	}
	return true
}

func (r *Report) HasWarnings() bool {
	for _, c := range r.Results {
		if c.Status == StatusWarn {
			return true
		}
	}
	return false
}

func (r *Report) Write(w io.Writer) {
	for _, c := range r.Results {
		_, _ = fmt.Fprintf(w, "  [%s] %s", c.Status, c.Name)
		if c.Detail != "" {
			_, _ = fmt.Fprintf(w, ": %s", c.Detail)
		}
		_, _ = fmt.Fprintln(w)
		if (c.Status == StatusFail || c.Status == StatusWarn) && c.Remediation != "" {
			for _, line := range strings.Split(strings.TrimSpace(c.Remediation), "\n") {
				_, _ = fmt.Fprintf(w, "        → %s\n", line)
			}
		}
	}
}

type Options struct {
	DataDir                string
	MinDiskBytes           uint64
	MinMemoryBytes         uint64
	RecommendedMemoryBytes uint64
}

func RunPreflight(ctx context.Context, opts Options) *Report {
	report := &Report{}

	cliResult := checkDockerCLI()
	report.Results = append(report.Results, cliResult)
	if cliResult.Status == StatusFail {
		report.Results = append(report.Results,
			skip("Docker daemon", "docker CLI missing"),
			skip("Docker Compose v2", "docker CLI missing"),
			skip("Docker memory", "docker CLI missing"),
		)
		report.Results = append(report.Results, runHostChecks(opts)...)
		return report
	}

	daemonResult, dockerVersion := checkDockerDaemon(ctx)
	report.Results = append(report.Results, daemonResult)
	report.DockerVersion = dockerVersion

	composeResult, composeVersion := checkComposeV2(ctx)
	report.Results = append(report.Results, composeResult)
	report.ComposeVersion = composeVersion

	if daemonResult.Status == StatusOK {
		report.Results = append(report.Results, checkDockerMemory(ctx, opts.MinMemoryBytes, opts.RecommendedMemoryBytes))
		report.DockerEngine = detectDockerEngine(ctx)
	} else {
		report.Results = append(report.Results, skip("Docker memory", "daemon unavailable"))
	}

	report.Results = append(report.Results, runHostChecks(opts)...)
	return report
}

func detectDockerEngine(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, preflightCheckTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "context", "inspect",
		"--format", "{{.Endpoints.docker.Host}}").CombinedOutput()
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(string(out)))
	switch {
	case strings.Contains(host, "colima"):
		return "colima"
	case strings.Contains(host, "orbstack"):
		return "orbstack"
	case strings.Contains(host, "podman"):
		return "podman"
	case strings.Contains(host, "docker.sock") || strings.HasPrefix(host, "tcp:") || strings.HasPrefix(host, "npipe:"):
		return "docker"
	default:
		return "other"
	}
}

func runHostChecks(opts Options) []CheckResult {
	var out []CheckResult
	if opts.DataDir != "" && opts.MinDiskBytes > 0 {
		out = append(out, checkDiskSpace(opts.DataDir, opts.MinDiskBytes))
	}
	out = append(out, checkHostPrereqs())
	return out
}

func skip(name types.CheckName, reason string) CheckResult {
	return CheckResult{Name: name, Status: StatusSkipped, Detail: reason}
}
