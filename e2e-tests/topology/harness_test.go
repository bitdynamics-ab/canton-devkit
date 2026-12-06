package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	v08 "github.com/bitdynamics-ab/canton-devkit/internal/splice/v08"
	v09 "github.com/bitdynamics-ab/canton-devkit/internal/splice/v09"
	v10 "github.com/bitdynamics-ab/canton-devkit/internal/splice/v10"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

const (
	enableEnv  = "DEVKIT_E2E_TOPOLOGY"
	tagsEnv    = "DEVKIT_E2E_TOPOLOGY_TAGS"
	resultsEnv = "DEVKIT_E2E_TOPOLOGY_RESULTS"
	keepEnv    = "DEVKIT_E2E_TOPOLOGY_KEEP"

	ledgerUser     = "ledger-api-user"
	ledgerAudience = "https://canton.network.global"
)

func requireTopologyE2E(t *testing.T) {
	t.Helper()
	if os.Getenv(enableEnv) == "" {
		t.Skipf("set %s=1 to run the real-LocalNet topology tests", enableEnv)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH")
	}
}

func spliceTags() []string {
	raw := os.Getenv(tagsEnv)
	if raw == "" {
		return topology.QualificationTargets()
	}
	var tags []string
	for _, tag := range strings.Split(raw, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

func adapterForMajor(major string) (splice.Adapter, error) {
	switch major {
	case "0.8":
		return v08.New(), nil
	case "0.9":
		return v09.New(), nil
	case "0.10":
		return v10.New(), nil
	}
	return nil, fmt.Errorf("topology tests cover Splice 0.8, 0.9 and 0.10, not %q", major)
}

type stackSpec struct {
	Name              string
	Tag               string
	Profiles          []string
	Env               map[string]string
	Overlays          []string
	AlphaParticipants []string
	Participants      []registry.Participant
}

type stack struct {
	t        *testing.T
	spec     stackSpec
	major    string
	tree     string
	dir      string
	project  string
	files    []string
	envFiles []string
	env      []string
	mem      *memSampler
}

func newStack(t *testing.T, spec stackSpec) *stack {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	v, err := resolveTag(ctx, spec.Tag)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := splice.Fetch(ctx, v, splice.CacheRoot(), io.Discard)
	if err != nil {
		t.Fatalf("fetch Splice %s: %v", spec.Tag, err)
	}
	adapter, err := adapterForMajor(v.Major)
	if err != nil {
		t.Fatal(err)
	}

	project := "topo-" + spec.Name + "-" + strings.ReplaceAll(spec.Tag, ".", "")
	dir := t.TempDir()
	builtins := spec.Participants
	if builtins == nil {
		builtins = registry.BuiltinTopology(spec.Tag, nil, nil, nil).Participants
	}
	rename, err := localnet.WriteContainerRenameOverlay(dir, project+"-", nil, builtins)
	if err != nil {
		t.Fatal(err)
	}
	loopback, err := localnet.WriteLoopbackPortsOverlay(dir, builtins, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	ports := freePorts(t, 5)
	overlayEnv := adapter.OverlayEnv(splice.InstanceParams{
		Name:       project,
		Version:    v,
		ProjectDir: tree,
		Ephemeral:  true,
		UIPortOverrides: map[string]int{
			"SV_UI_PORT":           ports[0],
			"APP_PROVIDER_UI_PORT": ports[1],
			"APP_USER_UI_PORT":     ports[2],
			"SWAGGER_UI_PORT":      ports[3],
			"DB_PORT":              ports[4],
		},
	})
	for k, val := range spec.Env {
		overlayEnv[k] = val
	}
	if spec.AlphaParticipants != nil {
		path, err := writeAlphaEnv(filepath.Join(tree, "env", "alpha-protocol-version.env"), dir, spec.AlphaParticipants)
		if err != nil {
			t.Fatal(err)
		}
		overlayEnv["ALPHA_PROTOCOL_VERSION_ENV"] = path
	}

	var files, envFiles []string
	for _, f := range adapter.ComposeFiles() {
		files = append(files, filepath.Join(tree, f))
	}
	files = append(files, rename, loopback)
	files = append(files, spec.Overlays...)
	for _, f := range adapter.EnvFiles() {
		envFiles = append(envFiles, filepath.Join(tree, f))
	}

	keys := make([]string, 0, len(overlayEnv))
	for k := range overlayEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := os.Environ()
	for _, k := range keys {
		env = append(env, k+"="+overlayEnv[k])
	}

	s := &stack{t: t, spec: spec, major: v.Major, tree: tree, dir: dir, project: project, files: files, envFiles: envFiles, env: env}
	s.down()
	t.Cleanup(s.cleanup)
	s.mem = startMemSampler(project + "-")
	t.Cleanup(s.recordResults)
	t.Logf("stack %s: Splice %s at %s", project, spec.Tag, tree)
	return s
}

func (s *stack) composeArgs(args ...string) []string {
	base := []string{"compose", "-p", s.project}
	for _, f := range s.files {
		base = append(base, "-f", f)
	}
	for _, f := range s.envFiles {
		base = append(base, "--env-file", f)
	}
	for _, p := range s.spec.Profiles {
		base = append(base, "--profile", p)
	}
	return append(base, args...)
}

func (s *stack) dc(timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", s.composeArgs(args...)...)
	cmd.Dir = s.tree
	cmd.Env = s.env
	return cmd.CombinedOutput()
}

func (s *stack) mustDC(timeout time.Duration, args ...string) []byte {
	s.t.Helper()
	out, err := s.dc(timeout, args...)
	if err != nil {
		s.t.Fatalf("docker compose %s: %v\n%s", strings.Join(args, " "), err, tail(out, 60))
	}
	return out
}

func (s *stack) services() []string {
	s.t.Helper()
	out := s.mustDC(time.Minute, "config", "--services")
	var svcs []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			svcs = append(svcs, line)
		}
	}
	sort.Strings(svcs)
	return svcs
}

type containerState struct {
	ID       string
	Status   string
	Health   string
	ExitCode string
}

func (s *stack) state(svc string) (containerState, error) {
	out, err := s.dc(30*time.Second, "ps", "-aq", svc)
	if err != nil {
		return containerState{}, fmt.Errorf("ps %s: %v (%s)", svc, err, strings.TrimSpace(string(out)))
	}
	id := strings.TrimSpace(string(out))
	if i := strings.IndexByte(id, '\n'); i >= 0 {
		id = id[:i]
	}
	if id == "" {
		return containerState{}, fmt.Errorf("%s: no container", svc)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "docker", "inspect", "-f",
		"{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|{{.State.ExitCode}}", id).CombinedOutput()
	if err != nil {
		return containerState{}, fmt.Errorf("inspect %s: %v (%s)", svc, err, strings.TrimSpace(string(raw)))
	}
	parts := strings.Split(strings.TrimSpace(string(raw)), "|")
	if len(parts) != 3 {
		return containerState{}, fmt.Errorf("inspect %s: unexpected %q", svc, raw)
	}
	return containerState{ID: id, Status: parts[0], Health: parts[1], ExitCode: parts[2]}, nil
}

func (s *stack) healthy(svc string) error {
	st, err := s.state(svc)
	if err != nil {
		return err
	}
	if st.Health != "healthy" {
		return fmt.Errorf("%s status=%s health=%s", svc, st.Status, st.Health)
	}
	return nil
}

func (s *stack) exited0(svc string) error {
	st, err := s.state(svc)
	if err != nil {
		return err
	}
	if st.Status != "exited" {
		return fmt.Errorf("%s status=%s", svc, st.Status)
	}
	if st.ExitCode != "0" {
		return fmt.Errorf("%s exited with code %s", svc, st.ExitCode)
	}
	return nil
}

func (s *stack) exec(svc string, args ...string) error {
	out, err := s.dc(45*time.Second, append([]string{"exec", "-T", svc}, args...)...)
	if err != nil {
		return fmt.Errorf("%s %s: %v (%s)", svc, strings.Join(args, " "), err, strings.TrimSpace(tail(out, 5)))
	}
	return nil
}

func (s *stack) grpcServing(port int) error {
	return s.exec("canton", "grpc-health-probe", "-addr=localhost:"+strconv.Itoa(port))
}

func (s *stack) httpHealthReady(port int) error {
	return s.exec("canton", "wget", "-Y", "off", "-q", "--tries=1", "--timeout=5", "-O", "/dev/null",
		"http://127.0.0.1:"+strconv.Itoa(port)+"/health/ready")
}

func (s *stack) usesHTTPHealth() bool { return s.major == "0.10" }

func (s *stack) participantReady(httpPort, grpcPort int) error {
	if s.usesHTTPHealth() {
		return s.httpHealthReady(httpPort)
	}
	return s.grpcServing(grpcPort)
}

func (s *stack) validatorReady(port int) error {
	return s.exec("splice", "wget", "--no-verbose", "--tries=1", "--spider",
		"http://localhost:"+strconv.Itoa(port)+"/api/validator/readyz")
}

func (s *stack) databaseExists(db string) error {
	out, err := s.dc(45*time.Second, "exec", "-T", "postgres", "psql", "-U", "cnadmin", "-d", "postgres",
		"-tAc", "SELECT 1 FROM pg_database WHERE datname='"+db+"'")
	if err != nil {
		return fmt.Errorf("psql: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) != "1" {
		return fmt.Errorf("database %s missing", db)
	}
	return nil
}

func (s *stack) hostPort(svc string, containerPort int) (int, error) {
	out, err := s.dc(30*time.Second, "port", svc, strconv.Itoa(containerPort))
	if err != nil {
		return 0, fmt.Errorf("port %s %d: %v (%s)", svc, containerPort, err, strings.TrimSpace(string(out)))
	}
	line := strings.TrimSpace(string(out))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	i := strings.LastIndexByte(line, ':')
	if i < 0 {
		return 0, fmt.Errorf("port %s %d: unexpected %q", svc, containerPort, line)
	}
	return strconv.Atoi(line[i+1:])
}

func (s *stack) waitHealthy(budget time.Duration, svcs ...string) {
	s.t.Helper()
	waitUntil(s.t, budget, 5*time.Second, strings.Join(svcs, "+")+" healthy", func() error {
		for _, svc := range svcs {
			if err := s.healthy(svc); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *stack) ledgerClient(containerPort int) *ledger.Client {
	s.t.Helper()
	port, err := s.hostPort("canton", containerPort)
	if err != nil {
		s.t.Fatal(err)
	}
	token, err := splice.SignToken(splice.CredentialInputs{User: ledgerUser, Audience: ledgerAudience})
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  "127.0.0.1:" + strconv.Itoa(port),
		PlainText: true,
		Token:     ledger.StaticToken(token),
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = c.Close() })
	return c
}

func (s *stack) down() {
	_, _ = s.dc(5*time.Minute, "down", "-v", "--remove-orphans", "--timeout", "20")
}

func (s *stack) cleanup() {
	if s.t.Failed() {
		s.dumpDiagnostics()
		if os.Getenv(keepEnv) != "" {
			s.t.Logf("kept stack %s; tear down with: docker compose -p %s down -v", s.project, s.project)
			return
		}
	}
	s.down()
}

func (s *stack) dumpDiagnostics() {
	if out, _ := s.dc(time.Minute, "ps", "-a"); len(out) > 0 {
		s.t.Logf("compose ps -a:\n%s", out)
	}
	dir := resultsDir()
	for _, svc := range []string{"canton", "splice", "postgres", "multi-sync-startup"} {
		out, _ := s.dc(time.Minute, "logs", "--no-color", "--tail", "2000", svc)
		if len(out) == 0 {
			continue
		}
		s.t.Logf("logs %s (tail 60):\n%s", svc, tail(out, 60))
		if dir != "" {
			_ = os.WriteFile(filepath.Join(dir, s.project+"-"+svc+".log"), out, 0o644)
		}
	}
}

func (s *stack) recordResults() {
	samples := s.mem.stop()
	dir := resultsDir()
	if dir == "" {
		return
	}
	result := map[string]any{
		"project":  s.project,
		"tag":      s.spec.Tag,
		"profiles": s.spec.Profiles,
		"env":      s.spec.Env,
		"passed":   !s.t.Failed(),
		"memory":   samples,
		"recorded": time.Now().UTC().Format(time.RFC3339),
	}
	b, err := json.MarshalIndent(result, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(dir, s.project+".json"), b, 0o644)
	}
}

func resultsDir() string {
	dir := os.Getenv(resultsEnv)
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return dir
}

func freePorts(t *testing.T, n int) []int {
	t.Helper()
	var listeners []net.Listener
	var ports []int
	for i := 0; i < n; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, l)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	for _, l := range listeners {
		_ = l.Close()
	}
	return ports
}

func waitUntil(t *testing.T, budget, interval time.Duration, what string, cond func() error) {
	t.Helper()
	deadline := time.Now().Add(budget)
	for {
		err := cond()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s: %v", budget, what, err)
		}
		time.Sleep(interval)
	}
}

func tail(b []byte, n int) string {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

type memStat struct {
	PeakBytes uint64 `json:"peak_bytes"`
	LastBytes uint64 `json:"last_bytes"`
	Samples   int    `json:"samples"`
}

type memSampler struct {
	prefix string
	mu     sync.Mutex
	stats  map[string]*memStat
	done   chan struct{}
	wg     sync.WaitGroup
}

func startMemSampler(prefix string) *memSampler {
	m := &memSampler{prefix: prefix, stats: map[string]*memStat{}, done: make(chan struct{})}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			m.sample()
			select {
			case <-m.done:
				return
			case <-ticker.C:
			}
		}
	}()
	return m
}

func (m *memSampler) sample() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "stats", "--no-stream", "--format", "{{.Name}}\t{{.MemUsage}}").Output()
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, usage, ok := strings.Cut(line, "\t")
		if !ok || !strings.HasPrefix(name, m.prefix) {
			continue
		}
		used, _, _ := strings.Cut(usage, "/")
		bytes, ok := parseMemSize(strings.TrimSpace(used))
		if !ok {
			continue
		}
		svc := strings.TrimPrefix(name, m.prefix)
		st := m.stats[svc]
		if st == nil {
			st = &memStat{}
			m.stats[svc] = st
		}
		st.Samples++
		st.LastBytes = bytes
		if bytes > st.PeakBytes {
			st.PeakBytes = bytes
		}
	}
}

func (m *memSampler) snapshot() map[string]memStat {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]memStat, len(m.stats))
	for k, v := range m.stats {
		out[k] = *v
	}
	return out
}

func (m *memSampler) stop() map[string]memStat {
	select {
	case <-m.done:
	default:
		close(m.done)
	}
	m.wg.Wait()
	return m.snapshot()
}

func parseMemSize(s string) (uint64, bool) {
	units := []struct {
		suffix string
		mult   float64
	}{
		{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
		{"GB", 1e9}, {"MB", 1e6}, {"kB", 1e3}, {"B", 1},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			f, err := strconv.ParseFloat(strings.TrimSuffix(s, u.suffix), 64)
			if err != nil {
				return 0, false
			}
			return uint64(f * u.mult), true
		}
	}
	return 0, false
}

func resolveTag(ctx context.Context, tag string) (splice.Version, error) {
	v, _, err := splice.ResolveOrUpstream(ctx, tag, true)
	if err != nil {
		return splice.Version{}, fmt.Errorf("resolve Splice %s: %w", tag, err)
	}
	return v, nil
}

func majorOf(t *testing.T, tag string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	v, err := resolveTag(ctx, tag)
	if err != nil {
		t.Fatal(err)
	}
	return v.Major
}

const alphaParticipantPrefix = "canton.participants."

func writeAlphaEnv(upstream, dir string, participants []string) (string, error) {
	raw, err := os.ReadFile(upstream)
	if err != nil {
		return "", err
	}
	keep := map[string]bool{}
	for _, p := range participants {
		keep[p] = true
	}
	present := map[string]bool{}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		_, value, ok := strings.Cut(line, "=")
		if !ok || !strings.HasPrefix(value, alphaParticipantPrefix) {
			lines = append(lines, line)
			continue
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(value, alphaParticipantPrefix), ".")
		if keep[name] {
			lines = append(lines, line)
			present[name] = true
		}
	}
	for _, p := range participants {
		if present[p] {
			continue
		}
		key := "ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_PARTICIPANTS_" + strings.ToUpper(strings.ReplaceAll(p, "-", "_"))
		lines = append(lines, key+"="+alphaParticipantPrefix+p+".parameters.alpha-version-support=yes")
	}
	path := filepath.Join(dir, "alpha-protocol-version.env")
	return path, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}
