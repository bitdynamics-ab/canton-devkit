package lifecycle

import (
	"context"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestCachedCaptureCantonPorts_ServesFromCache(t *testing.T) {
	resetCantonPortsCache()
	calls := 0
	origCapture := captureInstancePorts
	t.Cleanup(func() { captureInstancePorts = origCapture })
	captureInstancePorts = func(context.Context, *registry.State) map[string]int {
		calls++
		return map[string]int{"participant_admin_app-user": 61252}
	}
	for i := 0; i < 5; i++ {
		got := cachedCaptureCantonPorts(context.Background(), &registry.State{ComposeProject: "p"})
		if got["participant_admin_app-user"] != 61252 {
			t.Fatalf("iter %d: got %v", i, got)
		}
	}
	if calls != 1 {
		t.Errorf("captureInstancePorts called %d times across 5 cached lookups; want 1", calls)
	}
}

func TestCachedCaptureCantonPorts_EmptyProbeDoesNotPoisonCache(t *testing.T) {
	resetCantonPortsCache()
	calls := 0
	origCapture := captureInstancePorts
	t.Cleanup(func() { captureInstancePorts = origCapture })
	captureInstancePorts = func(context.Context, *registry.State) map[string]int {
		calls++
		if calls == 1 {
			return nil
		}
		return map[string]int{"participant_admin_app-user": 61252}
	}
	if got := cachedCaptureCantonPorts(context.Background(), &registry.State{ComposeProject: "p"}); len(got) != 0 {
		t.Errorf("first call: want empty (probe failure), got %v", got)
	}
	got := cachedCaptureCantonPorts(context.Background(), &registry.State{ComposeProject: "p"})
	if got["participant_admin_app-user"] != 61252 {
		t.Errorf("second call: want fresh probe, got %v", got)
	}
	if calls != 2 {
		t.Errorf("captureInstancePorts called %d times; want 2 (failure must not be cached)", calls)
	}
}

func TestReconcileOne_LockedAgainstConcurrentWrite(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	resetCantonPortsCache()

	initial := &registry.State{
		SchemaVersion:  registry.SchemaVersion,
		Name:           "inst",
		Status:         registry.StatusRunning,
		ComposeProject: "canton-inst",
		Ports: map[string]int{
			"participant_admin_app-user": 58953,
		},
		Credentials: map[string]registry.Credential{
			"app-user": {Role: "app-user", User: "alice", JWT: "OLD"},
		},
	}
	if err := registry.Write(initial); err != nil {
		t.Fatalf("seed write: %v", err)
	}

	origContainers := reconcileContainersList
	t.Cleanup(func() { reconcileContainersList = origContainers })
	reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) {
		return []ContainerHealth{{State: "running", Health: "healthy"}}, nil
	}

	origCore := coreServicesFor
	t.Cleanup(func() { coreServicesFor = origCore })
	coreServicesFor = func(string) []string { return nil }

	origCapture := captureInstancePorts
	t.Cleanup(func() { captureInstancePorts = origCapture })
	captureInstancePorts = func(context.Context, *registry.State) map[string]int {
		racy, err := registry.Read("inst")
		if err != nil {
			t.Errorf("concurrent-writer read: %v", err)
			return nil
		}
		racy.Credentials["app-user"] = registry.Credential{Role: "app-user", User: "alice", JWT: "NEW"}
		if err := registry.Write(racy); err != nil {
			t.Errorf("concurrent-writer write: %v", err)
		}
		return map[string]int{"participant_admin_app-user": 61252}
	}

	_, _, _ = ReconcileOne(context.Background(), "inst")

	got, err := registry.Read("inst")
	if err != nil {
		t.Fatalf("post-reconcile read: %v", err)
	}
	if got.Credentials["app-user"].JWT != "NEW" {
		t.Fatalf("ReconcileOne clobbered concurrent writer's Credentials.JWT = %q; want %q",
			got.Credentials["app-user"].JWT, "NEW")
	}
	if got.Ports["participant_admin_app-user"] != 61252 {
		t.Errorf("port drift not applied: got %d, want 61252",
			got.Ports["participant_admin_app-user"])
	}
}

func TestReconcileOne_KeepsARunningInstanceWhileSpliceIsStarting(t *testing.T) {
	for _, tc := range []struct {
		name        string
		beforeProbe registry.Status
	}{
		{"running before the probe", registry.StatusRunning},
		{"start finished during the probe", registry.StatusStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			resetCantonPortsCache()
			state := registry.NewState("inst", "0.10.4")
			state.Status = tc.beforeProbe
			state.ComposeProject = "canton-inst"
			if err := registry.Write(state); err != nil {
				t.Fatalf("seed: %v", err)
			}

			origList, origCore, origCapture := reconcileContainersList, coreServicesFor, captureInstancePorts
			t.Cleanup(func() {
				reconcileContainersList, coreServicesFor, captureInstancePorts = origList, origCore, origCapture
			})
			coreServicesFor = func(string) []string { return []string{"canton", "splice"} }
			captureInstancePorts = func(context.Context, *registry.State) map[string]int { return nil }
			reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) {
				state.Status = registry.StatusRunning
				if err := registry.Write(state); err != nil {
					t.Fatalf("finish start: %v", err)
				}
				return []ContainerHealth{
					{Service: "canton", State: "running", Health: "healthy"},
					{Service: "splice", State: "running", Health: "starting"},
				}, nil
			}

			ReconcileOne(context.Background(), "inst")

			got, err := registry.Read("inst")
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if got.Status != registry.StatusRunning {
				t.Errorf("status = %q, want %q", got.Status, registry.StatusRunning)
			}
		})
	}
}

func TestEvalStatus(t *testing.T) {
	healthy := ContainerHealth{State: "running", Health: "healthy"}
	noHealthcheckRunning := ContainerHealth{State: "running"}
	starting := ContainerHealth{State: "running", Health: "starting"}
	unhealthy := ContainerHealth{State: "running", Health: "unhealthy"}
	restarting := ContainerHealth{State: "restarting"}
	exited := ContainerHealth{State: "exited"}

	cases := []struct {
		name       string
		cached     registry.Status
		containers []ContainerHealth
		want       registry.Status
	}{
		{
			name:   "all healthy → running (the happy path)",
			cached: registry.StatusFailed,
			containers: []ContainerHealth{
				healthy, healthy, healthy,
			},
			want: registry.StatusRunning,
		},
		{
			name:       "no-healthcheck container is treated as healthy when running",
			cached:     registry.StatusFailed,
			containers: []ContainerHealth{healthy, noHealthcheckRunning, healthy},
			want:       registry.StatusRunning,
		},
		{
			name:       "any container restarting → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{healthy, restarting, healthy},
			want:       registry.StatusPartial,
		},
		{
			name:       "any container exited → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{healthy, exited},
			want:       registry.StatusPartial,
		},
		{
			name:       "any container unhealthy → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{healthy, unhealthy},
			want:       registry.StatusPartial,
		},
		{
			name:       "mixed healthy + starting (no bad) → partial",
			cached:     registry.StatusFailed,
			containers: []ContainerHealth{healthy, starting},
			want:       registry.StatusPartial,
		},
		{
			name:       "cached running + starting → running (up already found it ready)",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{healthy, starting},
			want:       registry.StatusRunning,
		},
		{
			name:       "cached running + starting + unhealthy → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{starting, unhealthy},
			want:       registry.StatusPartial,
		},
		{
			name:       "cached running + starting + restarting → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{starting, restarting},
			want:       registry.StatusPartial,
		},
		{
			name:       "cached running + starting + exited → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{starting, exited},
			want:       registry.StatusPartial,
		},
		{
			name:       "cached running + starting + paused → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{starting, {State: "paused", Health: "starting"}},
			want:       registry.StatusPartial,
		},
		{
			name:       "cached running + container only created → partial",
			cached:     registry.StatusRunning,
			containers: []ContainerHealth{healthy, {State: "created", Health: "starting"}},
			want:       registry.StatusPartial,
		},
		{
			name:       "cached partial + starting → partial",
			cached:     registry.StatusPartial,
			containers: []ContainerHealth{healthy, starting},
			want:       registry.StatusPartial,
		},
		{
			name:       "cached stopped + starting → partial (started out-of-band)",
			cached:     registry.StatusStopped,
			containers: []ContainerHealth{healthy, starting},
			want:       registry.StatusPartial,
		},
		{
			name:       "no containers + cached running → stopped (compose down ran elsewhere)",
			cached:     registry.StatusRunning,
			containers: nil,
			want:       registry.StatusStopped,
		},
		{
			name:       "no containers + cached failed → unchanged",
			cached:     registry.StatusFailed,
			containers: nil,
			want:       registry.StatusFailed,
		},
		{
			name:       "no containers + cached stopped → unchanged",
			cached:     registry.StatusStopped,
			containers: nil,
			want:       registry.StatusStopped,
		},
		{
			name:       "no containers + cached partial → failed (nothing to be partial about)",
			cached:     registry.StatusPartial,
			containers: nil,
			want:       registry.StatusFailed,
		},
		{
			name:       "cached stopped + all exited → stopped (localnet stop resting state)",
			cached:     registry.StatusStopped,
			containers: []ContainerHealth{exited, exited},
			want:       registry.StatusStopped,
		},
		{
			name:       "cached stopped + something running → running (started out-of-band)",
			cached:     registry.StatusStopped,
			containers: []ContainerHealth{healthy, healthy},
			want:       registry.StatusRunning,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := evalStatus(c.cached, c.containers, nil)
			if got != c.want {
				t.Errorf("evalStatus(%v, %d containers) = %v; want %v",
					c.cached, len(c.containers), got, c.want)
			}
		})
	}
}

func TestRefreshCantonPorts(t *testing.T) {
	t.Run("stale canton ports overwritten with live capture", func(t *testing.T) {
		state := &registry.State{
			ComposeProject: "canton-v2",
			Ports: map[string]int{
				"participant_admin_app-user":      58953,
				"participant_ledger_app-user":     58955,
				"participant_json_app-user":       58956,
				"app_user_ui":                     65320,
				"participant_admin_app-provider":  58954,
				"participant_ledger_app-provider": 58952,
				"participant_json_app-provider":   58957,
				"participant_admin_sv":            58950,
				"participant_ledger_sv":           58949,
				"participant_json_sv":             58951,
			},
		}

		origCapture := captureInstancePorts
		t.Cleanup(func() { captureInstancePorts = origCapture })
		captureInstancePorts = func(_ context.Context, state *registry.State) map[string]int {
			if state.ComposeProject != "canton-v2" {
				t.Errorf("captureInstancePorts got project %q, want canton-v2", state.ComposeProject)
			}
			return map[string]int{
				"participant_admin_app-user":      61252,
				"participant_ledger_app-user":     61247,
				"participant_json_app-user":       61246,
				"participant_admin_app-provider":  61253,
				"participant_ledger_app-provider": 61248,
				"participant_json_app-provider":   61249,
				"participant_admin_sv":            61251,
				"participant_ledger_sv":           61244,
				"participant_json_sv":             61245,
			}
		}

		changed := refreshCantonPorts(context.Background(), state, "v2")
		if !changed {
			t.Fatal("refreshCantonPorts returned false on a drifted port set")
		}
		if state.Ports["participant_admin_app-user"] != 61252 {
			t.Errorf("admin app-user = %d, want 61252", state.Ports["participant_admin_app-user"])
		}
		if state.Ports["participant_ledger_app-user"] != 61247 {
			t.Errorf("ledger app-user = %d, want 61247", state.Ports["participant_ledger_app-user"])
		}
		if state.Ports["app_user_ui"] != 65320 {
			t.Errorf("app_user_ui = %d, want 65320 (must not be touched)", state.Ports["app_user_ui"])
		}
	})

	t.Run("no diff returns false", func(t *testing.T) {
		state := &registry.State{
			ComposeProject: "canton-v2",
			Ports: map[string]int{
				"participant_admin_app-user":  61252,
				"participant_ledger_app-user": 61247,
			},
		}
		origCapture := captureInstancePorts
		t.Cleanup(func() { captureInstancePorts = origCapture })
		captureInstancePorts = func(context.Context, *registry.State) map[string]int {
			return map[string]int{
				"participant_admin_app-user":  61252,
				"participant_ledger_app-user": 61247,
			}
		}
		if refreshCantonPorts(context.Background(), state, "v2") {
			t.Error("refreshCantonPorts returned true when nothing diffed")
		}
	})

	t.Run("probe failure (empty map) leaves cached ports alone", func(t *testing.T) {
		state := &registry.State{
			ComposeProject: "canton-v2",
			Ports: map[string]int{
				"participant_admin_app-user": 99999,
			},
		}
		origCapture := captureInstancePorts
		t.Cleanup(func() { captureInstancePorts = origCapture })
		captureInstancePorts = func(context.Context, *registry.State) map[string]int { return nil }
		if refreshCantonPorts(context.Background(), state, "v2") {
			t.Error("refreshCantonPorts returned true on empty live capture")
		}
		if state.Ports["participant_admin_app-user"] != 99999 {
			t.Errorf("port was clobbered to %d on probe failure", state.Ports["participant_admin_app-user"])
		}
	})

	t.Run("partial probe keeps cached for missing keys", func(t *testing.T) {
		state := &registry.State{
			ComposeProject: "canton-v2",
			Ports: map[string]int{
				"participant_admin_app-user":  58953,
				"participant_ledger_app-user": 58955,
			},
		}
		origCapture := captureInstancePorts
		t.Cleanup(func() { captureInstancePorts = origCapture })
		captureInstancePorts = func(context.Context, *registry.State) map[string]int {
			return map[string]int{"participant_admin_app-user": 61252}
		}
		if !refreshCantonPorts(context.Background(), state, "v2") {
			t.Fatal("admin drifted but refresh returned false")
		}
		if state.Ports["participant_admin_app-user"] != 61252 {
			t.Errorf("admin = %d, want 61252", state.Ports["participant_admin_app-user"])
		}
		if state.Ports["participant_ledger_app-user"] != 58955 {
			t.Errorf("ledger clobbered to %d; want cached 58955 to survive", state.Ports["participant_ledger_app-user"])
		}
	})
}

func TestEvalStatus_CoreServices(t *testing.T) {
	core := []string{"canton", "splice", "postgres", "nginx"}
	healthy := func(svc string) ContainerHealth {
		return ContainerHealth{Service: svc, State: "running", Health: "healthy"}
	}
	noHealthcheck := func(svc string) ContainerHealth {
		return ContainerHealth{Service: svc, State: "running"}
	}
	restarting := func(svc string) ContainerHealth {
		return ContainerHealth{Service: svc, State: "restarting"}
	}

	t.Run("obs zombie (prometheus+grafana only) → failed", func(t *testing.T) {
		got := evalStatus(
			registry.StatusRunning,
			[]ContainerHealth{healthy("prometheus"), healthy("grafana")},
			core,
		)
		if got != registry.StatusFailed {
			t.Errorf("got %v, want failed — sidecar-only stack is not running", got)
		}
	})

	t.Run("core healthy + sidecars present → running (happy path with obs)", func(t *testing.T) {
		got := evalStatus(
			registry.StatusPartial,
			[]ContainerHealth{
				healthy("canton"), healthy("splice"), healthy("postgres"),
				noHealthcheck("nginx"),
				healthy("wallet-web-ui-sv"), healthy("scan-web-ui"),
				healthy("prometheus"), healthy("grafana"),
			},
			core,
		)
		if got != registry.StatusRunning {
			t.Errorf("got %v, want running — full stack with obs sidecars should not regress", got)
		}
	})

	t.Run("core present but canton restarting → partial (no regression)", func(t *testing.T) {
		got := evalStatus(
			registry.StatusRunning,
			[]ContainerHealth{
				restarting("canton"), healthy("splice"), healthy("postgres"),
				noHealthcheck("nginx"),
			},
			core,
		)
		if got != registry.StatusPartial {
			t.Errorf("got %v, want partial — restarting core member is degradation, not zombie", got)
		}
	})

	t.Run("one core service missing → failed", func(t *testing.T) {
		got := evalStatus(
			registry.StatusRunning,
			[]ContainerHealth{
				healthy("canton"), healthy("splice"), healthy("postgres"),
				healthy("wallet-web-ui-sv"),
			},
			core,
		)
		if got != registry.StatusFailed {
			t.Errorf("got %v, want failed — missing core service collapses to failed", got)
		}
	})

	t.Run("nil coreServices preserves old behaviour", func(t *testing.T) {
		got := evalStatus(
			registry.StatusRunning,
			[]ContainerHealth{healthy("prometheus"), healthy("grafana")},
			nil,
		)
		if got != registry.StatusRunning {
			t.Errorf("got %v, want running — nil core list must preserve old averaging", got)
		}
	})

	t.Run("non-core extras don't satisfy the check", func(t *testing.T) {
		got := evalStatus(
			registry.StatusRunning,
			[]ContainerHealth{
				healthy("wallet-web-ui-app-user"),
				healthy("scan-web-ui"),
				healthy("sv-web-ui"),
			},
			core,
		)
		if got != registry.StatusFailed {
			t.Errorf("got %v, want failed — non-core extras don't make a working instance", got)
		}
	})
}

func TestEvalStatus_CompletedOneShotsDoNotDegradeStatus(t *testing.T) {
	healthy := ContainerHealth{Service: "canton", State: "running", Health: "healthy"}
	completed := ContainerHealth{Service: "multi-sync-startup", State: "exited", ExitCode: 0, OneShot: true}
	failedOneShot := ContainerHealth{Service: "multi-sync-startup", State: "exited", ExitCode: 1, OneShot: true}

	if got := evalStatus(registry.StatusPartial, []ContainerHealth{healthy, completed}, nil); got != registry.StatusRunning {
		t.Errorf("healthy + completed one-shot = %q, want %q", got, registry.StatusRunning)
	}
	if got := evalStatus(registry.StatusRunning, []ContainerHealth{healthy, failedOneShot}, nil); got == registry.StatusRunning {
		t.Errorf("healthy + failed one-shot = %q, want a degraded status", got)
	}
}
