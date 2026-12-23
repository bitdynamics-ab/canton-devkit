package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func newFailedConfigUp(t *testing.T, name string) *configUp {
	t.Helper()
	u := newConfigUp(t)
	u.upErr = errors.New("compose up failed")
	if code, rec := u.up(name, labConfig); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("first up = %d at %s: %s", code, rec.failed, rec.cause)
	}
	u.upErr = nil
	return u
}

func healthyCoreContainers() []ContainerHealth {
	var out []ContainerHealth
	for _, service := range CoreServicesFor(configTag) {
		out = append(out, ContainerHealth{Service: service, State: "running", Health: "healthy"})
	}
	return out
}

func TestReconcileOne_AConfigInstanceIsNotRunningBeforeAnUpFinished(t *testing.T) {
	newFailedConfigUp(t, "lab")
	resetCantonPortsCache()
	prev := reconcileContainersList
	t.Cleanup(func() { reconcileContainersList = prev; resetCantonPortsCache() })
	reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) { return healthyCoreContainers(), nil }

	ReconcileOne(context.Background(), "lab")

	if s := readState(t, "lab"); s.Status != registry.StatusPartial {
		t.Errorf("status = %s, want partial: no up saved a plan", s.Status)
	}
}

func TestRunStart_FinishesTheUpOfAConfigInstance(t *testing.T) {
	u := newFailedConfigUp(t, "lab")

	code, rec, out := u.start("lab", true)
	if code != exitcode.ExitSuccess || u.stub.upCalls != 1 || !slices.Contains(rec.started, progress.StepLoadConfig) {
		t.Fatalf("start = %d, steps %v: %s", code, rec.started, out)
	}
	if want := "the last up of \"lab\" with its LocalNet config did not finish"; !strings.Contains(out, want) {
		t.Errorf("start says %q, want %q", out, want)
	}
	if s := readState(t, "lab"); s.Status != registry.StatusRunning || s.Topology.Applied != savedPlanFor(t, "lab").Digest {
		t.Fatalf("status %s, applied %q", s.Status, s.Topology.Applied)
	}

	markStopped(t, "lab")
	other := strings.Replace(labConfig, "  - name: alpha\n  - name: beta\n", "  - name: gamma\n", 1)
	if code, rec := u.up("lab", other); code != exitcode.ExitUserError || rec.failed != progress.StepPlan {
		t.Errorf("up with another file = %d at %s, want a refusal", code, rec.failed)
	}
}

func TestRunRestart_RefusesAConfigInstanceBeforeAnUpFinished(t *testing.T) {
	newFailedConfigUp(t, "lab")
	called := false
	var out, errw bytes.Buffer
	code := RunRestart(context.Background(), &out, &errw, &RestartOptions{Name: "lab", NewRunner: okRestarter(&called, nil)})
	if code != exitcode.ExitUserError || called || !strings.Contains(errw.String(), "Run `localnet up lab`") {
		t.Errorf("restart = %d, restarted %v: %s", code, called, errw.String())
	}
	if s := readState(t, "lab"); s.Status != registry.StatusFailed {
		t.Errorf("status = %s", s.Status)
	}
}

func TestStartOverHTTP_FinishesTheUpOfAConfigInstance(t *testing.T) {
	newFailedConfigUp(t, "lab")
	srv := stopStartMux(t)
	upOpts := stubStartPath(t, []containers.Info{{Service: "canton", State: "exited"}})
	resp, err := http.Post(srv.URL+"/api/instances/lab/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("start = %d, want 202 for a full up", resp.StatusCode)
	}
	if opts := nextUp(t, upOpts); opts.Name != "lab" {
		t.Errorf("up opts = %+v", opts)
	}
	waitJobsDrain(t, 5*time.Second)
}

func TestRunUp_AFailedUpKeepsWhatAPlainInstanceIs(t *testing.T) {
	u := newConfigUp(t)
	seedPlainInstance(t, "plain")
	data, err := localnetconfig.BuiltinYAML(registry.TopologyProfileDefault)
	if err != nil {
		t.Fatal(err)
	}
	u.upErr = errors.New("compose up failed")
	if code, rec := u.up("plain", string(data)); code != exitcode.ExitRuntimeFailure || rec.failed != progress.StepStartServices {
		t.Fatalf("up = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if s := readState(t, "plain"); s.Status != registry.StatusFailed || s.Topology.Applied != savedPlanFor(t, "plain").Digest {
		t.Errorf("status %s, applied %q, saved %s", s.Status, s.Topology.Applied, savedPlanFor(t, "plain").Digest)
	}
	u.upErr = nil
	if code, rec := u.up("plain", labConfig); code != exitcode.ExitUserError || rec.failed != progress.StepPlan || !strings.Contains(rec.cause, "validators.app-user") {
		t.Fatalf("up with another file = %d at %s: %s", code, rec.failed, rec.cause)
	}
	u.mustUp("plain", string(data))
}
