package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedMetricsState(name string, cantonPort, splicePort int) *registry.State {
	s := registry.NewState(name, "0.6.4")
	s.Ports = map[string]int{}
	if cantonPort > 0 {
		s.Ports[PortCantonMetrics] = cantonPort
	}
	if splicePort > 0 {
		s.Ports[PortSpliceMetrics] = splicePort
	}
	return s
}

func TestReconcileSharedTargets_DropsOrphanAndDeadStatuses(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	port := 30000
	register := func(name string, st registry.Status, inIndex bool) {
		port += 2
		s := seedMetricsState(name, port-1, port)
		if inIndex {
			s.Status = st
			if err := registry.Write(s); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
		if err := RegisterInstanceTargets(s); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}

	keep := []registry.Status{registry.StatusRunning, registry.StatusCreating, registry.StatusPaused}
	reap := []registry.Status{registry.StatusStopped, registry.StatusStopping, registry.StatusFailed, registry.StatusPartial}
	for _, st := range keep {
		register("keep-"+string(st), st, true)
	}
	for _, st := range reap {
		register("reap-"+string(st), st, true)
	}
	register("orphan", "", false)

	reconcileSharedTargets()

	for _, st := range keep {
		if !InstanceObservabilityEnabled("keep-" + string(st)) {
			t.Errorf("status %q target was reaped; want kept", st)
		}
	}
	for _, st := range reap {
		if InstanceObservabilityEnabled("reap-" + string(st)) {
			t.Errorf("status %q target was kept; want reaped", st)
		}
	}
	if InstanceObservabilityEnabled("orphan") {
		t.Error("orphan target was kept; want reaped (absent from index)")
	}
	if n := sharedTargetCount(); n != len(keep) {
		t.Errorf("sharedTargetCount = %d, want %d (kept statuses only)", n, len(keep))
	}
}

func TestRegisterInstanceTargets_WritesFileSDShape(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := seedMetricsState("demo", 54101, 54102)

	if err := RegisterInstanceTargets(s); err != nil {
		t.Fatalf("RegisterInstanceTargets: %v", err)
	}
	if !InstanceObservabilityEnabled("demo") {
		t.Fatal("InstanceObservabilityEnabled = false after register")
	}

	body, err := os.ReadFile(sharedTargetPath("demo"))
	if err != nil {
		t.Fatalf("read target file: %v", err)
	}
	var groups []fileSDGroup
	if err := json.Unmarshal(body, &groups); err != nil {
		t.Fatalf("target file is not valid file_sd JSON: %v\n%s", err, body)
	}
	if len(groups) != 2 {
		t.Fatalf("want 2 target groups (canton, splice), got %d", len(groups))
	}
	byComp := map[string]fileSDGroup{}
	for _, g := range groups {
		byComp[g.Labels["component"]] = g
	}
	canton, ok := byComp["canton"]
	if !ok {
		t.Fatal("no canton target group")
	}
	if got := canton.Targets[0]; got != "host.docker.internal:54101" {
		t.Errorf("canton target = %q, want host.docker.internal:54101", got)
	}
	if canton.Labels["instance"] != "demo" {
		t.Errorf("canton instance label = %q, want demo", canton.Labels["instance"])
	}
	if _, ok := byComp["splice"]; !ok {
		t.Error("no splice target group")
	}
}

func TestRegisterInstanceTargets_NoPortsFailsLoudly(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := seedMetricsState("noports", 0, 0)
	if err := RegisterInstanceTargets(s); err == nil {
		t.Fatal("RegisterInstanceTargets should fail when no metrics ports were captured")
	}
	if InstanceObservabilityEnabled("noports") {
		t.Error("no target file should have been written")
	}
}

func TestDeregisterInstanceTargets_Idempotent(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := DeregisterInstanceTargets("absent"); err != nil {
		t.Errorf("deregister of absent instance should be a no-op, got %v", err)
	}
	s := seedMetricsState("demo", 1, 2)
	_ = RegisterInstanceTargets(s)
	if err := DeregisterInstanceTargets("demo"); err != nil {
		t.Fatalf("deregister: %v", err)
	}
	if InstanceObservabilityEnabled("demo") {
		t.Error("target file should be gone after deregister")
	}
}

type recordingSharedRunner struct {
	upCalled, stopCalled bool
	upErr                error
}

func (r *recordingSharedRunner) Up(context.Context) error { r.upCalled = true; return r.upErr }
func (r *recordingSharedRunner) Stop(context.Context, bool) error {
	r.stopCalled = true
	return nil
}
func (r *recordingSharedRunner) DiscoverPort(context.Context, string, int) (int, error) {
	return 39090, nil
}

func stubSharedRunner(t *testing.T, rec sharedComposeOps) {
	t.Helper()
	orig := newSharedRunner
	newSharedRunner = func(string, []string, string, io.Writer) sharedComposeOps { return rec }
	t.Cleanup(func() { newSharedRunner = orig })
}

func TestNewSharedRunner_RefusesDockerUnderGoTest(t *testing.T) {
	t.Setenv(allowSharedStackInTestsEnv, "")
	got := newSharedRunner("compose.yaml", nil, t.TempDir(), io.Discard)
	r, ok := got.(refusedSharedRunner)
	if !ok {
		t.Fatalf("newSharedRunner under go test = %T, want refusedSharedRunner", got)
	}
	ctx := context.Background()
	if err := r.Up(ctx); !errors.Is(err, errSharedStackRefusedInTest) {
		t.Errorf("Up = %v, want errSharedStackRefusedInTest", err)
	}
	if err := r.Stop(ctx, true); !errors.Is(err, errSharedStackRefusedInTest) {
		t.Errorf("Stop = %v, want errSharedStackRefusedInTest", err)
	}
	if port, err := r.DiscoverPort(ctx, "prometheus", 9090); port != 0 || !errors.Is(err, errSharedStackRefusedInTest) {
		t.Errorf("DiscoverPort = (%d, %v), want (0, errSharedStackRefusedInTest)", port, err)
	}

	t.Setenv(allowSharedStackInTestsEnv, "1")
	if _, ok := newSharedRunner("compose.yaml", nil, t.TempDir(), io.Discard).(*docker.ComposeRunner); !ok {
		t.Errorf("with %s=1 newSharedRunner should build the real *docker.ComposeRunner", allowSharedStackInTestsEnv)
	}
}

func TestTeardownSharedStackIfIdle_RefcountGate(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	rec := &recordingSharedRunner{}
	stubSharedRunner(t, rec)

	if err := materializeSharedAssets(); err != nil {
		t.Fatalf("materialize: %v", err)
	}

	_ = RegisterInstanceTargets(seedMetricsState("a", 1, 2))
	_ = RegisterInstanceTargets(seedMetricsState("b", 3, 4))
	if err := TeardownSharedStackIfIdle(context.Background(), io.Discard); err != nil {
		t.Fatalf("teardown: %v", err)
	}
	if rec.stopCalled {
		t.Error("teardown stopped the shared stack while 2 instances still reference it")
	}

	_ = DeregisterInstanceTargets("a")
	rec.stopCalled = false
	_ = TeardownSharedStackIfIdle(context.Background(), io.Discard)
	if rec.stopCalled {
		t.Error("teardown stopped the shared stack while 1 instance still references it")
	}

	_ = DeregisterInstanceTargets("b")
	rec.stopCalled = false
	_ = TeardownSharedStackIfIdle(context.Background(), io.Discard)
	if !rec.stopCalled {
		t.Error("teardown did NOT stop the shared stack when no instances reference it")
	}
}

func TestMaterializeSharedAssets_WritesComposeAndConfig(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := materializeSharedAssets(); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	for _, p := range []string{
		sharedComposeFile(),
		sharedPromConfigFile(),
		filepath.Join(sharedGrafanaProvDir(), "datasources"),
		sharedGrafanaDashDir(),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected materialised asset %s: %v", p, err)
		}
	}
	body, _ := os.ReadFile(sharedPromConfigFile())
	if !strings.Contains(string(body), "file_sd_configs") {
		t.Error("shared-prometheus.yml should use file_sd_configs")
	}
}

func TestSharedObservabilityRoot_HonorsRegistryOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", dir)
	if got := SharedObservabilityRoot(); !strings.HasPrefix(got, dir) {
		t.Errorf("SharedObservabilityRoot = %q, want under %q", got, dir)
	}
}
