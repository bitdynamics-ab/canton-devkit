package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type bootstrapRecorder struct {
	started []string
	waited  [][]string
	err     error
}

func (b *bootstrapRecorder) StartOneShot(_ context.Context, service string) error {
	if b == nil {
		return nil
	}
	b.started = append(b.started, service)
	return b.err
}

func (b *bootstrapRecorder) WaitForOneShots(_ context.Context, services ...string) error {
	if b == nil {
		return nil
	}
	b.waited = append(b.waited, services)
	return nil
}

type stepRecorder struct {
	progress.NopProgress
	started []progress.Step
	failed  progress.Step
	summary string
	cause   error
}

func (r *stepRecorder) StartStep(step progress.Step, _ string) { r.started = append(r.started, step) }
func (r *stepRecorder) FailStep(step progress.Step, summary string, cause error) {
	r.failed, r.summary, r.cause = step, summary, cause
}

func runMultiSyncUp(t *testing.T, version string, profiles []string, stub *composeRunnerStub) (int, *stepRecorder) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	projectDir := fakeSpliceProject(t)
	rec := &stepRecorder{}
	code := RunUp(context.Background(), rec, &UpOptions{
		Name:          "ms",
		Version:       version,
		Profiles:      profiles,
		KnownProfiles: append(Feature().Profiles, multiSyncProfile),
		SkipPreflight: true,
		FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
			return projectDir, nil
		},
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
			return stub
		},
	})
	return code, rec
}

func TestRunUp_MultiSyncBootstrapsTheAppSynchronizerAfterHealthy(t *testing.T) {
	stub := &composeRunnerStub{}
	code, rec := runMultiSyncUp(t, "0.10.2", []string{multiSyncProfile}, stub)
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, failed step %q: %s %v", code, rec.failed, rec.summary, rec.cause)
	}
	if stub.firstCall != "UpExcept" || !reflect.DeepEqual(stub.excluded, bootstrapServices([]string{multiSyncProfile})) {
		t.Errorf("first call %q excluded %v; the first compose up must skip the one-shots", stub.firstCall, stub.excluded)
	}
	if !reflect.DeepEqual(stub.started, []string{"multi-sync-ready"}) {
		t.Errorf("started one-shots = %v", stub.started)
	}
	if !reflect.DeepEqual(stub.waited, [][]string{{"multi-sync-startup", "multi-sync-ready"}}) {
		t.Errorf("waited for %v", stub.waited)
	}
	wait := slices.Index(rec.started, progress.StepWaitHealthy)
	if wait < 0 || slices.Index(rec.started, progress.StepBootstrapSynchronizers) != wait+1 {
		t.Errorf("bootstrap must follow wait_healthy: %v", rec.started)
	}
	state, err := registry.Read("ms")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != registry.StatusRunning || state.Topology == nil || state.Topology.Profile != registry.TopologyProfileMultiSync {
		t.Errorf("status %q topology %+v", state.Status, state.Topology)
	}
	if !state.SynchronizersBootstrapped {
		t.Error("the record does not say that the bootstrap finished")
	}
	if !slices.Contains(state.Profiles, multiSyncProfile) {
		t.Errorf("profiles = %v", state.Profiles)
	}
}

func TestRunUp_DefaultProfileSkipsTheBootstrap(t *testing.T) {
	stub := &composeRunnerStub{}
	if code, rec := runMultiSyncUp(t, "0.10.2", nil, stub); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.summary)
	} else if slices.Contains(rec.started, progress.StepBootstrapSynchronizers) {
		t.Errorf("default profile started %v", rec.started)
	}
	if stub.firstCall != "Up" || len(stub.started) != 0 || len(stub.waited) != 0 {
		t.Errorf("first call %q, one-shots started %v waited %v", stub.firstCall, stub.started, stub.waited)
	}
}

func TestRunUp_MultiSyncBootstrapFailureCarriesItsCodeAndHint(t *testing.T) {
	stub := &composeRunnerStub{}
	stub.err = errors.New(`one-shot service "multi-sync-startup" exited with code 1: Participant has already been initialized for synchronizer`)
	code, rec := runMultiSyncUp(t, "0.10.2", []string{multiSyncProfile}, stub)
	if code != exitcode.ExitRuntimeFailure {
		t.Fatalf("RunUp = %d, want exitcode.ExitRuntimeFailure", code)
	}
	if rec.failed != progress.StepBootstrapSynchronizers {
		t.Errorf("failed step = %q", rec.failed)
	}
	if progress.CodeOf(rec.cause) != ErrCodeSynchronizerBootstrap {
		t.Errorf("code = %q", progress.CodeOf(rec.cause))
	}
	if !strings.Contains(rec.cause.Error(), "localnet remove") {
		t.Errorf("cause should carry the remediation hint: %v", rec.cause)
	}
	if state, _ := registry.Read("ms"); state == nil || state.Status != registry.StatusFailed || state.SynchronizersBootstrapped {
		t.Errorf("state = %+v", state)
	}
}

func TestBootstrapHint(t *testing.T) {
	cases := map[string]string{
		"Participant has already been initialized for synchronizer x": "localnet remove",
		"app-synchronizer.sc:12: not found: value appSequencer":       "DevKit bug",
		"The synchronizer cannot be bootstrapped: sequencer busy":     "canton container logs",
		"exit status 1": "",
	}
	for log, want := range cases {
		got := bootstrapHint(log)
		if want == "" && got != "" || want != "" && !strings.Contains(got, want) {
			t.Errorf("bootstrapHint(%q) = %q, want it to mention %q", log, got, want)
		}
	}
	if err := withBootstrapHint(errors.New("exit status 1")); err.Error() != "exit status 1" {
		t.Errorf("an unmatched error must pass through unchanged: %v", err)
	}
}

func TestServiceNamesAndExcludeServices(t *testing.T) {
	infos := []containers.Info{{Service: "splice"}, {Service: "canton"}, {Service: "splice"}, {Service: ""}, {Service: "multi-sync-ready"}}
	names := serviceNames(infos)
	if !reflect.DeepEqual(names, []string{"canton", "multi-sync-ready", "splice"}) {
		t.Errorf("serviceNames = %v", names)
	}
	if got := excludeServices(names, bootstrapServices([]string{multiSyncProfile})); !reflect.DeepEqual(got, []string{"canton", "splice"}) {
		t.Errorf("excludeServices = %v", got)
	}
}

func TestRerunBootstrapMarksPartialOnFailure(t *testing.T) {
	seedRunningInstance(t, "rb")
	state, _ := registry.Read("rb")
	for _, tc := range []struct {
		err  error
		want int
	}{
		{errors.New("boom"), exitcode.ExitRuntimeFailure},
		{fmt.Errorf("timed out: %w", context.DeadlineExceeded), exitcode.ExitTimeout},
	} {
		var errw bytes.Buffer
		state.Status = registry.StatusRunning
		if got := rerunBootstrap(context.Background(), &errw, &bootstrapRecorder{err: tc.err}, state); got != tc.want {
			t.Errorf("rerunBootstrap(%v) = %d, want %d", tc.err, got, tc.want)
		}
		if persisted, _ := registry.Read("rb"); persisted.Status != registry.StatusPartial || persisted.SynchronizersBootstrapped {
			t.Errorf("status = %q, bootstrapped = %v, want partial and false", persisted.Status, persisted.SynchronizersBootstrapped)
		}
		if !strings.Contains(errw.String(), "synchronizer bootstrap failed") {
			t.Errorf("stderr = %q", errw.String())
		}
	}
}

func seedMultiSyncInstance(t *testing.T, name string, status registry.Status) {
	t.Helper()
	seedRunningInstance(t, name)
	s, _ := registry.Read(name)
	s.SpliceVersion = "0.10.2"
	s.Profiles = []string{multiSyncProfile}
	s.Status = status
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func TestRunRestart_MultiSyncSkipsOneShotsAndRebootstraps(t *testing.T) {
	seedMultiSyncInstance(t, "rs-ms", registry.StatusRunning)
	stubProjectContainers(t, "canton", "splice", "multi-sync-startup", "multi-sync-ready")
	boot := &bootstrapRecorder{}
	var restarted []string
	var out, errBuf bytes.Buffer
	code := RunRestart(context.Background(), &out, &errBuf, &RestartOptions{
		Name: "rs-ms",
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeRestarter {
			return restarterFn{
				restart:   func(_ context.Context, svc ...string) error { restarted = svc; return nil },
				wait:      func(context.Context) error { return nil },
				bootstrap: boot,
			}
		},
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunRestart = %d; stderr=%q", code, errBuf.String())
	}
	if !reflect.DeepEqual(restarted, []string{"canton", "splice"}) {
		t.Errorf("restarted %v", restarted)
	}
	if !reflect.DeepEqual(boot.started, []string{"multi-sync-ready"}) || len(boot.waited) != 1 {
		t.Errorf("bootstrap started %v waited %v", boot.started, boot.waited)
	}
}

func TestRunStart_MultiSyncStartsAllButOneShotsAndRebootstraps(t *testing.T) {
	for _, skipWait := range []bool{false, true} {
		t.Run(fmt.Sprintf("skipWait=%v", skipWait), func(t *testing.T) {
			seedMultiSyncInstance(t, "st-ms", registry.StatusStopped)
			boot := &bootstrapRecorder{}
			var started []string
			opts := &StartOptions{
				Name:     "st-ms",
				SkipWait: skipWait,
				listContainers: func(context.Context, string) ([]containers.Info, error) {
					return []containers.Info{
						{Service: "canton", State: "exited"},
						{Service: "multi-sync-startup", State: "exited"},
						{Service: "multi-sync-ready", State: "exited"},
					}, nil
				},
				NewRunner: fakeStarter(starterFn{
					start: func(context.Context) error {
						t.Fatal("multi-sync start must name its services")
						return nil
					},
					startServices: func(_ context.Context, svc ...string) error { started = svc; return nil },
					wait:          func(context.Context) error { return nil },
					bootstrap:     boot,
				}),
				runUp: func(context.Context, progress.Progress, *UpOptions) int {
					t.Fatal("must not fall back to up when containers exist")
					return exitcode.ExitRuntimeFailure
				},
			}
			var out, errb bytes.Buffer
			if exit := RunStart(context.Background(), progress.NewTextProgress(&out, &errb), &out, &errb, opts); exit != exitcode.ExitSuccess {
				t.Fatalf("RunStart exit=%d, stderr=%s", exit, errb.String())
			}
			if !reflect.DeepEqual(started, []string{"canton"}) {
				t.Errorf("started %v", started)
			}
			if skipWait != (len(boot.started) == 0) {
				t.Errorf("skipWait=%v but bootstrap started %v", skipWait, boot.started)
			}
			if state, _ := registry.Read("st-ms"); state.SynchronizersBootstrapped == skipWait {
				t.Errorf("skipWait=%v but bootstrapped = %v", skipWait, state.SynchronizersBootstrapped)
			}
		})
	}
}

func TestReconcileOne_MultiSyncRunsOnlyAfterItsBootstrap(t *testing.T) {
	core := []ContainerHealth{}
	for _, service := range CoreServicesFor("0.10.2") {
		core = append(core, ContainerHealth{Service: service, State: "running", Health: "healthy"})
	}
	oneShots := func(startup, ready ContainerHealth) []ContainerHealth {
		startup.Service, ready.Service = multiSyncStartupService, multiSyncReadyService
		return []ContainerHealth{startup, ready}
	}
	finished := ContainerHealth{State: "exited"}
	unfinished := oneShots(ContainerHealth{State: "running"}, ContainerHealth{State: "running"})

	cases := []struct {
		name         string
		cached       registry.Status
		bootstrapped bool
		oneShots     []ContainerHealth
		want         registry.Status
	}{
		{name: "running, one-shots finished", cached: registry.StatusRunning, oneShots: oneShots(finished, finished), want: registry.StatusRunning},
		{name: "partial, one-shots finished", cached: registry.StatusPartial, oneShots: oneShots(finished, finished), want: registry.StatusRunning},
		{name: "failed, one-shots finished", cached: registry.StatusFailed, oneShots: oneShots(finished, finished), want: registry.StatusRunning},
		{name: "failed, one-shots never created", cached: registry.StatusFailed, want: registry.StatusPartial},
		{name: "partial, one-shots never created", cached: registry.StatusPartial, want: registry.StatusPartial},
		{name: "failed, one-shots not finished", cached: registry.StatusFailed, oneShots: unfinished, want: registry.StatusPartial},
		{name: "running, one-shots pruned", cached: registry.StatusRunning, want: registry.StatusRunning},
		{name: "partial, one-shots pruned after they finished", cached: registry.StatusPartial, bootstrapped: true, want: registry.StatusRunning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seedMultiSyncInstance(t, "rec-ms", tc.cached)
			state, _ := registry.Read("rec-ms")
			state.SynchronizersBootstrapped = tc.bootstrapped
			if err := registry.Write(state); err != nil {
				t.Fatal(err)
			}
			resetCantonPortsCache()
			origList, origCapture := reconcileContainersList, captureCantonPorts
			t.Cleanup(func() { reconcileContainersList, captureCantonPorts = origList, origCapture })
			captureCantonPorts = func(context.Context, string, []registry.Participant) map[string]int { return nil }
			reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) {
				return append(slices.Clone(core), tc.oneShots...), nil
			}

			ReconcileOne(context.Background(), "rec-ms")

			if got, _ := registry.Read("rec-ms"); got.Status != tc.want {
				t.Errorf("status = %q, want %q", got.Status, tc.want)
			}
		})
	}
}

func fakeDockerWithUnfinishedBootstrap(t *testing.T, leftOver string) (calls func() string) {
	t.Helper()
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh not available")
	}
	bin := t.TempDir()
	callLog := filepath.Join(bin, "calls.log")
	script := `#!/bin/sh
echo "$*" >>'` + callLog + `'
case "$*" in
*"ps --all --format json")
  printf '{"Service":"canton","State":"running"}\n{"Service":"splice","State":"running"}\n'
  printf '{"Service":"multi-sync-startup","State":"exited"}\n{"Service":"multi-sync-ready","State":"created"}\n' ;;
*"ps --all --format"*)
  printf 'ms-canton\trunning\thealthy\tcanton\t0\nms-splice\trunning\thealthy\tsplice\t0\n'
  if [ -e '` + bin + `/bootstrapped' ]; then
    printf 'ms-startup\texited\t\tmulti-sync-startup\t0\nms-ready\texited\t\tmulti-sync-ready\t0\n'
  else
    printf '` + leftOver + `'
  fi ;;
*"up -d --no-recreate --build multi-sync-ready")
  : >'` + bin + `/bootstrapped' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin)
	return func() string {
		b, err := os.ReadFile(callLog)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestStartAndRestartFinishAnUnfinishedBootstrap(t *testing.T) {
	leftOvers := map[string]string{
		"never started": "",
		"interrupted":   `ms-startup\texited\t\tmulti-sync-startup\t0\nms-ready\tcreated\t\tmulti-sync-ready\t0\n`,
		"failed":        `ms-startup\texited\t\tmulti-sync-startup\t1\nms-ready\tcreated\t\tmulti-sync-ready\t0\n`,
	}
	commands := map[string]func(ctx context.Context, out, errw io.Writer) int{
		"start": func(ctx context.Context, out, errw io.Writer) int {
			return RunStart(ctx, progress.NewTextProgress(out, errw), out, errw, &StartOptions{Name: "ms"})
		},
		"restart": func(ctx context.Context, out, errw io.Writer) int {
			return RunRestart(ctx, out, errw, &RestartOptions{Name: "ms"})
		},
	}
	for left, rows := range leftOvers {
		for command, run := range commands {
			t.Run(command+" after a bootstrap that was "+left, func(t *testing.T) {
				seedMultiSyncInstance(t, "ms", registry.StatusFailed)
				calls := fakeDockerWithUnfinishedBootstrap(t, rows)
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				var out, errw bytes.Buffer
				if code := run(ctx, &out, &errw); code != exitcode.ExitSuccess {
					t.Fatalf("exit = %d, stderr = %q", code, errw.String())
				}
				if got := calls(); !strings.Contains(got, command+" canton splice\n") || !strings.Contains(got, "--profile multi-sync up -d --no-recreate --build multi-sync-ready\n") {
					t.Errorf("docker calls:\n%s", got)
				}
				if state, _ := registry.Read("ms"); state.Status != registry.StatusRunning || !state.SynchronizersBootstrapped {
					t.Errorf("status = %q, bootstrapped = %v, want running and true", state.Status, state.SynchronizersBootstrapped)
				}
			})
		}
	}
}
