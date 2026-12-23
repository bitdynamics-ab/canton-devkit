package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	readinessTimeout  = 25 * time.Minute
	readinessPollWait = 3 * time.Second
)

var spliceHealthCheck = []string{"bash", "/app/health-check.sh"}

type ComposeRunner struct {
	ProjectName  string
	ComposeFiles []string
	EnvFiles     []string
	Env          []string
	WorkDir      string
	LogWriter    io.Writer
	Profiles     []string

	OneShotServices []string
	NotAwaited      []string

	commandFn func(ctx context.Context, name string, arg ...string) *exec.Cmd
}

func (c *ComposeRunner) command(ctx context.Context, args ...string) *exec.Cmd {
	var cmd *exec.Cmd
	if c.commandFn != nil {
		cmd = c.commandFn(ctx, "docker", args...)
	} else {
		cmd = exec.CommandContext(ctx, "docker", args...)
	}
	cmd.Dir = c.WorkDir
	if c.Env != nil {
		cmd.Env = c.Env
	}
	return cmd
}

func workDirOrFallback(dir string) string {
	if dir != "" {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
	}
	return os.TempDir()
}

func (c *ComposeRunner) RemainingContainers(ctx context.Context) ([]string, error) {
	cmd := c.command(ctx, "ps", "-aq",
		"--filter", "label=com.docker.compose.project="+c.ProjectName)
	cmd.Dir = workDirOrFallback(c.WorkDir)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker ps for project %q: %w", c.ProjectName, err)
	}
	return strings.Fields(string(out)), nil
}

func (c *ComposeRunner) composeBase() []string {
	args := []string{"compose", "-p", c.ProjectName}
	for _, f := range c.ComposeFiles {
		args = append(args, "-f", f)
	}
	for _, ef := range c.EnvFiles {
		args = append(args, "--env-file", ef)
	}
	for _, p := range c.Profiles {
		args = append(args, "--profile", p)
	}
	return args
}

func (c *ComposeRunner) Up(ctx context.Context) error {
	// --wait is omitted deliberately: compose's --wait surfaces transient
	// "unhealthy" states as fatal during long Splice onboarding, so
	// WaitForHealthy does its own polling with a Splice-sized timeout.
	services, err := c.Services(ctx)
	if err != nil {
		return err
	}
	if err := c.removeContainersExcept(ctx, services); err != nil {
		return err
	}
	return c.runLogged(ctx, "docker compose up", "up", "-d")
}

func (c *ComposeRunner) UpExcept(ctx context.Context, excluded ...string) error {
	services, err := c.Services(ctx)
	if err != nil {
		return err
	}
	var selected []string
	for _, s := range services {
		if !slices.Contains(excluded, s) {
			selected = append(selected, s)
		}
	}
	if len(selected) == 0 {
		return fmt.Errorf("docker compose up: no services left after excluding %s", strings.Join(excluded, ", "))
	}
	if err := c.removeContainersExcept(ctx, selected); err != nil {
		return err
	}
	return c.runLogged(ctx, "docker compose up", append([]string{"up", "-d"}, selected...)...)
}

func (c *ComposeRunner) removeContainersExcept(ctx context.Context, services []string) error {
	cmd := c.command(ctx, "ps", "-a",
		"--filter", "label=com.docker.compose.project="+c.ProjectName,
		"--format", `{{.ID}} {{.Label "com.docker.compose.service"}}`)
	cmd.Dir = workDirOrFallback(c.WorkDir)
	existing, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("docker ps for project %q: %w", c.ProjectName, withStderr(err))
	}
	var leftover []string
	for line := range strings.Lines(string(existing)) {
		id, service, _ := strings.Cut(strings.TrimSpace(line), " ")
		if service != "" && !slices.Contains(services, service) {
			leftover = append(leftover, id)
		}
	}
	if len(leftover) == 0 {
		return nil
	}
	out, err := c.command(ctx, append([]string{"rm", "--force"}, leftover...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("remove containers left from an earlier start: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (c *ComposeRunner) Services(ctx context.Context) ([]string, error) {
	args := append(c.composeBase(), "config", "--services")
	out, err := c.command(ctx, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("docker compose config --services: %w", withStderr(err))
	}
	return strings.Fields(string(out)), nil
}

func withStderr(err error) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) || len(bytes.TrimSpace(exit.Stderr)) == 0 {
		return err
	}
	return fmt.Errorf("%w\n%s", err, bytes.TrimSpace(exit.Stderr))
}

func (c *ComposeRunner) StartServices(ctx context.Context, services ...string) error {
	return c.runLogged(ctx, "docker compose start", append([]string{"start"}, services...)...)
}

func (c *ComposeRunner) StartOneShot(ctx context.Context, service string) error {
	err := c.runLogged(ctx, "docker compose up "+service, "up", "-d", "--no-recreate", "--build", service)
	if err != nil {
		return c.withFailedOneShotLogs(ctx, err)
	}
	return nil
}

func (c *ComposeRunner) WaitForOneShots(ctx context.Context, services ...string) error {
	for {
		args := append(c.composeBase(), "ps", "--all", "--format", psRowFormat)
		out, err := c.command(ctx, args...).Output()
		if err == nil {
			done, failure := oneShotProgress(out, services)
			if failure != nil {
				return c.withOneShotLogs(ctx, failure)
			}
			if done {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for %s to finish: %w", strings.Join(services, ", "), ctx.Err())
		case <-time.After(readinessPollWait):
		}
	}
}

func oneShotProgress(raw []byte, services []string) (done bool, failure *OneShotFailure) {
	rows := map[string]psRow{}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		if row, ok := parsePsRow(scanner.Text()); ok && row.Service != "" {
			rows[row.Service] = row
		}
	}
	done = true
	for _, s := range services {
		row, ok := rows[s]
		if !ok || row.State != "exited" {
			done = false
			continue
		}
		if row.ExitCode != 0 {
			return false, &OneShotFailure{Service: s, ExitCode: row.ExitCode}
		}
	}
	return done, nil
}

func (c *ComposeRunner) withFailedOneShotLogs(ctx context.Context, cause error) error {
	args := append(c.composeBase(), "ps", "--all", "--format", psRowFormat)
	out, err := c.command(ctx, args...).Output()
	if err != nil {
		return cause
	}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		row, ok := parsePsRow(scanner.Text())
		if ok && c.oneShotSet()[row.Service] && row.State == "exited" && row.ExitCode != 0 {
			return c.withOneShotLogs(ctx, fmt.Errorf("%w: %w", cause, &OneShotFailure{Service: row.Service, ExitCode: row.ExitCode}))
		}
	}
	return cause
}

func (c *ComposeRunner) runLogged(ctx context.Context, what string, args ...string) error {
	cmd := c.command(ctx, append(c.composeBase(), args...)...)
	cmd.Stdout = c.LogWriter
	cmd.Stderr = c.LogWriter

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %w", what, err)
	}
	return nil
}

func (c *ComposeRunner) WaitForHealthy(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()

	var lastSnapshot []byte
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for services to become healthy.\nLast `docker compose ps` snapshot:\n%s", formatHealthSnapshot(lastSnapshot))
		default:
		}

		raw, ready, fatal := c.healthSnapshotRaw(ctx)
		if raw != nil {
			lastSnapshot = raw
		}
		if fatal != nil {
			return c.withOneShotLogs(ctx, fatal)
		}
		if ready {
			return nil
		}

		if c.allBlockersAreSpliceStarting(lastSnapshot) && c.spliceReady(ctx, lastSnapshot) {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for services to become healthy.\nLast `docker compose ps` snapshot:\n%s", formatHealthSnapshot(lastSnapshot))
		case <-time.After(readinessPollWait):
		}
	}
}

func (c *ComposeRunner) allBlockersAreSpliceStarting(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	oneShot := c.oneShotSet()
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	sawSplice := false
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		row, ok := parsePsRow(line)
		if !ok {
			return false
		}
		if ClassifyContainer(row.State, row.Health, row.ExitCode, oneShot[row.Service]).Healthy() {
			continue
		}
		if row.State != "running" || row.Health != "starting" || !strings.HasSuffix(row.Name, "-splice") {
			return false
		}
		sawSplice = true
	}
	return sawSplice
}

func (c *ComposeRunner) spliceReady(ctx context.Context, raw []byte) bool {
	name := spliceContainerName(raw)
	return name != "" && c.SpliceReady(ctx, name)
}

func (c *ComposeRunner) SpliceReady(ctx context.Context, container string) bool {
	check := c.healthCheck(ctx, container)
	if len(check) == 0 {
		return false
	}
	if c.execSucceeds(ctx, container, check...) {
		return true
	}
	return slices.Equal(check, spliceHealthCheck) &&
		c.execSucceeds(ctx, container, "curl", "-sf", "-o", "/dev/null", "http://localhost:2903/api/validator/readyz")
}

func (c *ComposeRunner) healthCheck(ctx context.Context, container string) []string {
	inspectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := c.command(inspectCtx, "container", "inspect", "--format", "{{json .Config.Healthcheck.Test}}", container).Output()
	if err != nil {
		return nil
	}
	var test []string
	if json.Unmarshal(out, &test) != nil || len(test) < 2 {
		return nil
	}
	switch test[0] {
	case "CMD":
		return test[1:]
	case "CMD-SHELL":
		return []string{"/bin/sh", "-c", test[1]}
	}
	return nil
}

func (c *ComposeRunner) execSucceeds(ctx context.Context, container string, argv ...string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.command(probeCtx, append([]string{"exec", container}, argv...)...).Run() == nil
}

func spliceContainerName(raw []byte) string {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		row, ok := parsePsRow(scanner.Text())
		if !ok {
			continue
		}
		if strings.HasSuffix(row.Name, "-splice") {
			return row.Name
		}
	}
	return ""
}

func formatHealthSnapshot(raw []byte) string {
	if len(raw) == 0 {
		return "  (no services reported)"
	}
	var b strings.Builder
	b.WriteString("  NAME                              STATE        HEALTH\n")
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		row, ok := parsePsRow(line)
		if !ok {
			continue
		}
		state := row.State
		if state == "exited" && strings.Count(line, "\t") >= 4 {
			state = fmt.Sprintf("exited (%d)", row.ExitCode)
		}
		fmt.Fprintf(&b, "  %-32s  %-11s  %s\n", row.Name, state, row.Health)
	}
	return b.String()
}

func (c *ComposeRunner) healthSnapshot(ctx context.Context) (ready bool, fatal error) {
	_, ready, fatal = c.healthSnapshotRaw(ctx)
	return ready, fatal
}

func (c *ComposeRunner) healthSnapshotRaw(ctx context.Context) (raw []byte, ready bool, fatal error) {
	args := append(c.composeBase(), "ps", "--all", "--format", psRowFormat)
	out, err := c.command(ctx, args...).Output()
	if err != nil {
		return nil, false, nil
	}
	out = withoutServices(out, c.NotAwaited)
	ready, fatal = classifyHealth(out, c.oneShotSet())
	return out, ready, fatal
}

func withoutServices(raw []byte, services []string) []byte {
	var kept []byte
	for line := range bytes.Lines(raw) {
		if row, ok := parsePsRow(string(line)); ok && slices.Contains(services, row.Service) {
			continue
		}
		kept = append(kept, line...)
	}
	return kept
}

// Splice's container healthchecks routinely report `unhealthy` for a
// stretch during onboarding before settling green. The container is
// alive and `restart: always` brings it back if it does crash — so a
// transient `unhealthy` is not proof of irrecoverable failure. The
// WaitForHealthy timeout (with the post-mortem `docker compose ps`
// snapshot in the error message) is the actual gate; classifyHealth's
// job is just "is this snapshot good enough to stop polling?", and the
// honest answer for unhealthy is "no, wait".
func classifyHealth(raw []byte, oneShot map[string]bool) (ready bool, fatal error) {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	count := 0
	waiting := false
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		row, ok := parsePsRow(line)
		if !ok {
			return false, nil
		}
		count++

		isOneShot := oneShot[row.Service]
		switch ClassifyContainer(row.State, row.Health, row.ExitCode, isOneShot) {
		case VerdictFailed:
			if isOneShot && row.State == "exited" {
				return false, &OneShotFailure{Service: row.Service, ExitCode: row.ExitCode}
			}
			return false, fmt.Errorf("service %q is in state %q", row.Name, row.State)
		case VerdictWaiting:
			waiting = true
		}
	}
	return count > 0 && !waiting, nil
}

func (c *ComposeRunner) oneShotSet() map[string]bool {
	set := make(map[string]bool, len(c.OneShotServices))
	for _, s := range c.OneShotServices {
		set[s] = true
	}
	return set
}

const oneShotLogTail = 60

func (c *ComposeRunner) withOneShotLogs(ctx context.Context, fatal error) error {
	var failure *OneShotFailure
	if !errors.As(fatal, &failure) {
		return fatal
	}
	args := append(c.composeBase(), "logs", "--no-color", "--tail", strconv.Itoa(oneShotLogTail), failure.Service)
	out, err := c.command(ctx, args...).CombinedOutput()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return fatal
	}
	return fmt.Errorf("%w\nLast %d log lines of %s:\n%s", fatal, oneShotLogTail, failure.Service, out)
}

func (c *ComposeRunner) DetectOneShotServices(ctx context.Context) ([]string, error) {
	args := append(c.composeBase(), "config", "--format", "json")
	out, err := c.command(ctx, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("docker compose config: %w", err)
	}
	return oneShotServicesFromConfig(out)
}

func (c *ComposeRunner) Endpoints(ctx context.Context) map[string]string {
	endpoints := make(map[string]string)
	args := append(c.composeBase(), "ps", "--format", "{{.Name}}\t{{.Publishers}}")
	out, err := c.command(ctx, args...).Output()
	if err != nil {
		return endpoints
	}

	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		endpoints[parts[0]] = strings.TrimSpace(parts[1])
	}
	return endpoints
}

func (c *ComposeRunner) Ps(ctx context.Context) ([]byte, error) {
	args := append(c.composeBase(), "ps", "--all", "--format", "{{.Name}}\t{{.State}}\t{{.Health}}\t{{.Image}}\t{{json .Publishers}}\t{{.Service}}\t{{.ExitCode}}")
	out, err := c.command(ctx, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("docker compose ps: %w", err)
	}
	return out, nil
}

func (c *ComposeRunner) DiscoverPort(ctx context.Context, service string, containerPort int) (int, error) {
	args := append(c.composeBase(), "port", service, fmt.Sprintf("%d", containerPort))
	out, err := c.command(ctx, args...).Output()
	if err != nil {
		// "no port published" returns exit 1 with empty output —
		// surface as port=0 rather than an error.
		return 0, nil
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return 0, nil
	}
	if i := strings.LastIndexByte(s, ':'); i >= 0 {
		s = s[i+1:]
	}
	var port int
	if _, err := fmt.Sscanf(s, "%d", &port); err != nil {
		return 0, fmt.Errorf("parse port %q for %s/%d: %w", s, service, containerPort, err)
	}
	return port, nil
}

// TEARDOWN IS `-p`-ONLY — it deliberately omits the `-f` compose files,
// `--env-file`, and `--profile` flags (i.e. it does NOT use
// composeBase). Every Splice LocalNet service is profile-gated
// (`profiles: [sv, app-provider, app-user, multi-sync]`); when `-f` is
// present, `docker compose down` applies profile filtering and removes
// ONLY non-profiled + explicitly-enabled-profile services — which for
// Splice is the empty set. The result is a silent no-op (exit 0) that
// leaves every container running. This is documented compose behavior
// (https://docs.docker.com/compose/how-tos/profiles/#stop-application-and-services-with-specific-profiles),
// not a version bug. Tearing down by project label (`-p`) is
// profile-agnostic and removes the whole project — exactly what `down`
// and `remove` want, and what ForceStop already relies on. See
// CONTRIBUTING.md "Docker Compose teardown must be `-p`-only".
func (c *ComposeRunner) Stop(ctx context.Context, removeVolumes bool) error {
	args := []string{"compose", "-p", c.ProjectName, "down", "--remove-orphans"}
	if removeVolumes {
		args = append(args, "--volumes", "--rmi", "local")
	}
	cmd := c.command(ctx, args...)
	cmd.Dir = workDirOrFallback(c.WorkDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker compose down failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	if c.LogWriter != nil {
		_, _ = c.LogWriter.Write(out)
	}
	return nil
}

func (c *ComposeRunner) Down(ctx context.Context) error {
	return c.Stop(ctx, true)
}

func (c *ComposeRunner) forceCommand(ctx context.Context, args ...string) *exec.Cmd {
	if c.commandFn != nil {
		return c.commandFn(ctx, "docker", args...)
	}
	return exec.CommandContext(ctx, "docker", args...)
}

func (c *ComposeRunner) ForceStop(ctx context.Context, removeVolumes bool) error {
	args := []string{"compose", "-p", c.ProjectName, "down", "--remove-orphans", "--timeout", "10"}
	if removeVolumes {
		args = append(args, "--volumes", "--rmi", "local")
	}
	out, err := c.forceCommand(ctx, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker compose down (force) failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	if c.LogWriter != nil {
		_, _ = c.LogWriter.Write(out)
	}
	return nil
}

func (c *ComposeRunner) Pause(ctx context.Context) error {
	args := append(c.composeBase(), "pause")
	cmd := c.command(ctx, args...)
	cmd.Stdout = c.LogWriter
	cmd.Stderr = c.LogWriter
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker compose pause failed: %w", err)
	}
	return nil
}

func (c *ComposeRunner) Unpause(ctx context.Context) error {
	args := append(c.composeBase(), "unpause")
	cmd := c.command(ctx, args...)
	cmd.Stdout = c.LogWriter
	cmd.Stderr = c.LogWriter
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker compose unpause failed: %w", err)
	}
	return nil
}

func (c *ComposeRunner) Restart(ctx context.Context, services ...string) error {
	args := append(c.composeBase(), "restart")
	args = append(args, services...)
	cmd := c.command(ctx, args...)
	cmd.Stdout = c.LogWriter
	cmd.Stderr = c.LogWriter
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker compose restart failed: %w", err)
	}
	return nil
}

// TEARDOWN IS `-p`-ONLY for the same reason Stop is (see Stop's godoc):
// every Splice service is profile-gated, so a `-f`-driven `compose stop`
// would apply profile filtering and no-op. Targeting by project label is
// profile-agnostic and stops the whole project. See CONTRIBUTING.md
// "Docker Compose teardown must be `-p`-only".
func (c *ComposeRunner) StopContainers(ctx context.Context) error {
	cmd := c.command(ctx, "compose", "-p", c.ProjectName, "stop")
	cmd.Dir = workDirOrFallback(c.WorkDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker compose stop failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	if c.LogWriter != nil {
		_, _ = c.LogWriter.Write(out)
	}
	return nil
}

// `-p`-only for the same profile-filtering reason as StopContainers.
func (c *ComposeRunner) Start(ctx context.Context) error {
	cmd := c.command(ctx, "compose", "-p", c.ProjectName, "start")
	cmd.Dir = workDirOrFallback(c.WorkDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker compose start failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	if c.LogWriter != nil {
		_, _ = c.LogWriter.Write(out)
	}
	return nil
}
