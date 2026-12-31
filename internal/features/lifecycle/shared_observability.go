package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/assets"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const SharedObservabilityProject = "canton-devkit-observability"

const (
	sharedPrometheusContainer = SharedObservabilityProject + "-prometheus"
	metricsContainerPort      = 10013

	grafanaDashboardUID = "canton-localnet-v1"

	PortCantonMetrics = "canton_metrics"
	PortSpliceMetrics = "splice_metrics"
)

var ErrSharedStackNotRunning = errors.New("shared observability stack is not running")

var sharedLockTimeout = 10 * time.Second

var errSharedStackBusy = errors.New("another command is using the shared observability stack")

type sharedComposeOps interface {
	Up(ctx context.Context) error
	Stop(ctx context.Context, removeVolumes bool) error
	DiscoverPort(ctx context.Context, service string, containerPort int) (int, error)
	ContainerNetworks(ctx context.Context, container string) ([]string, error)
	ConnectNetwork(ctx context.Context, network, container string) error
	DisconnectNetwork(ctx context.Context, network, container string) error
}

const allowSharedStackInTestsEnv = "CANTON_DEVKIT_TEST_ALLOW_SHARED_STACK"

var errSharedStackRefusedInTest = errors.New("shared observability stack refused under go test: " +
	"stub newSharedRunner, or set " + allowSharedStackInTestsEnv + "=1")

var newSharedRunner = func(composeFile string, env []string, workDir string, logw io.Writer) sharedComposeOps {
	if testing.Testing() && os.Getenv(allowSharedStackInTestsEnv) != "1" {
		return refusedSharedRunner{}
	}
	return &docker.ComposeRunner{
		ProjectName:  SharedObservabilityProject,
		ComposeFiles: []string{composeFile},
		Env:          env,
		WorkDir:      workDir,
		LogWriter:    logw,
	}
}

type refusedSharedRunner struct{}

func (refusedSharedRunner) Up(context.Context) error         { return errSharedStackRefusedInTest }
func (refusedSharedRunner) Stop(context.Context, bool) error { return errSharedStackRefusedInTest }
func (refusedSharedRunner) DiscoverPort(context.Context, string, int) (int, error) {
	return 0, errSharedStackRefusedInTest
}
func (refusedSharedRunner) ContainerNetworks(context.Context, string) ([]string, error) {
	return nil, errSharedStackRefusedInTest
}
func (refusedSharedRunner) ConnectNetwork(context.Context, string, string) error {
	return errSharedStackRefusedInTest
}
func (refusedSharedRunner) DisconnectNetwork(context.Context, string, string) error {
	return errSharedStackRefusedInTest
}

func SharedObservabilityRoot() string {
	return filepath.Join(registry.Root(), "_observability")
}

func sharedTargetsDir() string { return filepath.Join(SharedObservabilityRoot(), "targets") }
func sharedComposeFile() string {
	return filepath.Join(SharedObservabilityRoot(), "shared-observability.yaml")
}
func sharedPromConfigFile() string {
	return filepath.Join(SharedObservabilityRoot(), "shared-prometheus.yml")
}
func sharedGrafanaProvDir() string {
	return filepath.Join(SharedObservabilityRoot(), "grafana", "provisioning")
}
func sharedGrafanaDashDir() string {
	return filepath.Join(SharedObservabilityRoot(), "grafana", "dashboards")
}
func sharedTargetPath(instance string) string {
	return filepath.Join(sharedTargetsDir(), instance+".json")
}

type fileSDGroup struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

func targetGroupsFor(state *registry.State) []fileSDGroup {
	var groups []fileSDGroup
	add := func(component string, port int) {
		if port <= 0 {
			return
		}
		groups = append(groups, fileSDGroup{
			Targets: []string{fmt.Sprintf("%s%s:%d", state.ContainerPrefix, component, metricsContainerPort)},
			Labels:  map[string]string{"instance": state.Name, "component": component},
		})
	}
	add("canton", state.Ports[PortCantonMetrics])
	add("splice", state.Ports[PortSpliceMetrics])
	return groups
}

func RegisterInstanceTargets(state *registry.State) error {
	groups := targetGroupsFor(state)
	if len(groups) == 0 {
		return fmt.Errorf("instance %q has no captured metrics ports (%s/%s) to scrape",
			state.Name, PortCantonMetrics, PortSpliceMetrics)
	}
	if err := os.MkdirAll(sharedTargetsDir(), 0o755); err != nil {
		return fmt.Errorf("create shared targets dir: %w", err)
	}
	body, err := json.MarshalIndent(groups, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal file_sd targets: %w", err)
	}
	return writeFileAtomic(sharedTargetPath(state.Name), append(body, '\n'))
}

func DeregisterInstanceTargets(instance string) error {
	if err := os.Remove(sharedTargetPath(instance)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func RegisterInstanceAndEnsureStack(ctx context.Context, state *registry.State, logw io.Writer) (SharedStackPorts, error) {
	release, lockErr := lockSharedStack(ctx)
	if lockErr == nil {
		defer release()
	}
	if err := RegisterInstanceTargets(state); err != nil {
		return SharedStackPorts{}, err
	}
	if lockErr != nil {
		return SharedStackPorts{}, fmt.Errorf("%q is registered but not connected yet, and the next "+
			"`localnet up --profile observability` of any instance connects it: %w", state.Name, lockErr)
	}
	reconcileSharedTargets()
	ports, err := EnsureSharedStack(ctx, logw)
	if err != nil {
		return ports, err
	}
	return ports, attachSharedPrometheus(ctx, sharedRunner(logw), state)
}

func releaseSharedObservability(ctx context.Context, state *registry.State) error {
	if release, err := lockSharedStack(ctx); err == nil {
		defer release()
	}
	if err := DeregisterInstanceTargets(state.Name); err != nil {
		return err
	}
	if _, err := os.Stat(sharedComposeFile()); os.IsNotExist(err) {
		return nil
	}
	runner := sharedRunner(io.Discard)
	networks, inspectErr := runner.ContainerNetworks(ctx, sharedPrometheusContainer)
	stackIsGone := inspectErr != nil
	if stackIsGone || !slices.Contains(networks, state.DockerNetwork) {
		return nil
	}
	return runner.DisconnectNetwork(ctx, state.DockerNetwork, sharedPrometheusContainer)
}

func attachSharedPrometheus(ctx context.Context, runner sharedComposeOps, state *registry.State) error {
	networks, err := runner.ContainerNetworks(ctx, sharedPrometheusContainer)
	if err != nil || slices.Contains(networks, state.DockerNetwork) {
		return err
	}
	return runner.ConnectNetwork(ctx, state.DockerNetwork, sharedPrometheusContainer)
}

func attachRegisteredInstances(ctx context.Context, runner sharedComposeOps) {
	for _, instance := range sharedTargetInstances() {
		if state, err := registry.Read(instance); err == nil {
			_ = attachSharedPrometheus(ctx, runner, state)
		}
	}
}

func sharedRunner(logw io.Writer) sharedComposeOps {
	return newSharedRunner(sharedComposeFile(), sharedStackEnv(), SharedObservabilityRoot(), logw)
}

func DeregisterInstanceAndTeardownIfIdle(ctx context.Context, instance string, logw io.Writer) error {
	release, lockErr := lockSharedStack(ctx)
	if lockErr == nil {
		defer release()
	}
	if err := DeregisterInstanceTargets(instance); err != nil {
		return err
	}
	if lockErr != nil {
		return lockErr
	}
	reconcileSharedTargets()
	return TeardownSharedStackIfIdle(ctx, logw)
}

func reconcileSharedTargets() {
	entries, err := os.ReadDir(sharedTargetsDir())
	if err != nil {
		return
	}
	idx, err := registry.ReadIndex()
	if err != nil {
		return
	}
	status := make(map[string]registry.Status, len(idx.Entries))
	for _, e := range idx.Entries {
		status[e.Name] = e.Status
	}
	for _, ent := range entries {
		if ent.IsDir() || filepath.Ext(ent.Name()) != ".json" {
			continue
		}
		name := strings.TrimSuffix(ent.Name(), ".json")
		st, known := status[name]
		if !known || sharedTargetDeadStatus(st) {
			_ = os.Remove(filepath.Join(sharedTargetsDir(), ent.Name()))
		}
	}
}

func sharedTargetDeadStatus(st registry.Status) bool {
	switch st {
	case registry.StatusStopped, registry.StatusStopping,
		registry.StatusFailed, registry.StatusPartial:
		return true
	default:
		return false
	}
}

func InstanceObservabilityEnabled(instance string) bool {
	_, err := os.Stat(sharedTargetPath(instance))
	return err == nil
}

func sharedTargetCount() int { return len(sharedTargetInstances()) }

func sharedTargetInstances() []string {
	entries, err := os.ReadDir(sharedTargetsDir())
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && !e.IsDir() {
			names = append(names, name)
		}
	}
	return names
}

type SharedStackPorts struct {
	PrometheusPort int
	GrafanaPort    int
}

func EnsureSharedStack(ctx context.Context, logw io.Writer) (SharedStackPorts, error) {
	if err := materializeSharedAssets(); err != nil {
		return SharedStackPorts{}, err
	}
	runner := sharedRunner(logw)
	if err := runner.Up(ctx); err != nil {
		return SharedStackPorts{}, fmt.Errorf("start shared observability stack: %w", err)
	}
	attachRegisteredInstances(ctx, runner)
	return discoverSharedPorts(ctx, runner)
}

func TeardownSharedStackIfIdle(ctx context.Context, logw io.Writer) error {
	if sharedTargetCount() > 0 {
		return nil
	}
	if _, err := os.Stat(sharedComposeFile()); os.IsNotExist(err) {
		return nil
	}
	runner := sharedRunner(logw)
	return runner.Stop(ctx, true)
}

func SharedPrometheusEndpoint(ctx context.Context) (string, int, error) {
	runner := sharedRunner(io.Discard)
	port, err := runner.DiscoverPort(ctx, "prometheus", 9090)
	if err != nil || port == 0 {
		return "", 0, ErrSharedStackNotRunning
	}
	return "127.0.0.1", port, nil
}

func SharedGrafanaURL(ctx context.Context, instance string) string {
	runner := sharedRunner(io.Discard)
	port, err := runner.DiscoverPort(ctx, "grafana", 3000)
	if err != nil || port == 0 {
		return ""
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/d/%s", port, grafanaDashboardUID)
	if instance != "" {
		url += "?var-instance=" + instance
	}
	return url
}

func discoverSharedPorts(ctx context.Context, runner sharedComposeOps) (SharedStackPorts, error) {
	prom, err := runner.DiscoverPort(ctx, "prometheus", 9090)
	if err != nil {
		return SharedStackPorts{}, fmt.Errorf("discover shared prometheus port: %w", err)
	}
	graf, _ := runner.DiscoverPort(ctx, "grafana", 3000)
	return SharedStackPorts{PrometheusPort: prom, GrafanaPort: graf}, nil
}

func sharedStackEnv() []string {
	return []string{
		"PROM_CONFIG_FILE=" + sharedPromConfigFile(),
		"PROM_TARGETS_DIR=" + sharedTargetsDir(),
		"GRAFANA_PROVISIONING_DIR=" + sharedGrafanaProvDir(),
		"GRAFANA_DASHBOARDS_DIR=" + sharedGrafanaDashDir(),
		"PROMETHEUS_HOST_PORT=0",
		"GRAFANA_HOST_PORT=0",
	}
}

func materializeSharedAssets() error {
	root := SharedObservabilityRoot()
	if err := os.MkdirAll(sharedTargetsDir(), 0o755); err != nil {
		return fmt.Errorf("create shared observability root: %w", err)
	}
	for src, dest := range map[string]string{
		"compose/shared-observability.yaml": sharedComposeFile(),
		"compose/shared-prometheus.yml":     sharedPromConfigFile(),
	} {
		data, err := fs.ReadFile(assets.FS, src)
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", src, err)
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dest, err)
		}
	}
	return fs.WalkDir(assets.FS, "grafana", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(root, path), 0o755)
		}
		data, err := fs.ReadFile(assets.FS, path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, path), data, 0o644)
	})
}

func writeFileAtomic(dest string, data []byte) error {
	tmp := dest + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
