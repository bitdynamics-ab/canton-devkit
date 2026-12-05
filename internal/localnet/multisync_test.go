package localnet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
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
	NopProgress
	started []Step
	failed  Step
	summary string
	cause   error
}

func (r *stepRecorder) StartStep(step Step, _ string) { r.started = append(r.started, step) }
func (r *stepRecorder) FailStep(step Step, summary string, cause error) {
	r.failed, r.summary, r.cause = step, summary, cause
}

func runMultiSyncUp(t *testing.T, version string, profiles []string, stub *composeRunnerStub) (int, *stepRecorder) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	projectDir := fakeSpliceProject(t)
	rec := &stepRecorder{}
	code := RunUp(context.Background(), rec, &UpOptions{
		Name:          "ms",
		Version:       version,
		Profiles:      profiles,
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
	code, rec := runMultiSyncUp(t, "0.10.2", []string{MultiSyncProfileName}, stub)
	if code != ExitSuccess {
		t.Fatalf("RunUp = %d, failed step %q: %s %v", code, rec.failed, rec.summary, rec.cause)
	}
	if stub.firstCall != "UpExcept" || !reflect.DeepEqual(stub.excluded, MultiSyncOneShots()) {
		t.Errorf("first call %q excluded %v; the first compose up must skip the one-shots", stub.firstCall, stub.excluded)
	}
	if !reflect.DeepEqual(stub.started, []string{"multi-sync-ready"}) {
		t.Errorf("started one-shots = %v", stub.started)
	}
	if !reflect.DeepEqual(stub.waited, [][]string{{"multi-sync-startup", "multi-sync-ready"}}) {
		t.Errorf("waited for %v", stub.waited)
	}
	wait := slices.Index(rec.started, StepWaitHealthy)
	if wait < 0 || slices.Index(rec.started, StepBootstrapSynchronizers) != wait+1 {
		t.Errorf("bootstrap must follow wait_healthy: %v", rec.started)
	}
	state, err := registry.Read("ms")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != registry.StatusRunning || state.Topology == nil || state.Topology.Profile != registry.TopologyProfileMultiSync {
		t.Errorf("status %q topology %+v", state.Status, state.Topology)
	}
	if !slices.Contains(state.Profiles, MultiSyncProfileName) {
		t.Errorf("profiles = %v", state.Profiles)
	}
}

func TestRunUp_DefaultProfileSkipsTheBootstrap(t *testing.T) {
	stub := &composeRunnerStub{}
	if code, rec := runMultiSyncUp(t, "0.10.2", nil, stub); code != ExitSuccess {
		t.Fatalf("RunUp = %d: %s", code, rec.summary)
	} else if slices.Contains(rec.started, StepBootstrapSynchronizers) {
		t.Errorf("default profile started %v", rec.started)
	}
	if stub.firstCall != "Up" || len(stub.started) != 0 || len(stub.waited) != 0 {
		t.Errorf("first call %q, one-shots started %v waited %v", stub.firstCall, stub.started, stub.waited)
	}
}

func TestRunUp_MultiSyncBootstrapFailureCarriesItsCodeAndHint(t *testing.T) {
	stub := &composeRunnerStub{}
	stub.err = errors.New(`one-shot service "multi-sync-startup" exited with code 1: Participant has already been initialized for synchronizer`)
	code, rec := runMultiSyncUp(t, "0.10.2", []string{MultiSyncProfileName}, stub)
	if code != ExitRuntimeFailure {
		t.Fatalf("RunUp = %d, want ExitRuntimeFailure", code)
	}
	if rec.failed != StepBootstrapSynchronizers {
		t.Errorf("failed step = %q", rec.failed)
	}
	if CodeOf(rec.cause) != ErrCodeSynchronizerBootstrap {
		t.Errorf("code = %q", CodeOf(rec.cause))
	}
	if !strings.Contains(rec.cause.Error(), "localnet remove") {
		t.Errorf("cause should carry the remediation hint: %v", rec.cause)
	}
	if state, _ := registry.Read("ms"); state == nil || state.Status != registry.StatusFailed {
		t.Errorf("state = %+v", state)
	}
}

func TestRunUp_MultiSyncNeedsSplice08(t *testing.T) {
	stub := &composeRunnerStub{}
	code, rec := runMultiSyncUp(t, "0.6.12", []string{MultiSyncProfileName}, stub)
	if code != ExitUserError {
		t.Fatalf("RunUp = %d, want ExitUserError", code)
	}
	if rec.failed != StepPreflight || !strings.Contains(rec.summary, "Splice 0.8 or later") {
		t.Errorf("failed %q: %q", rec.failed, rec.summary)
	}
	if stub.upCalls != 0 {
		t.Error("no service may start on an unsupported version")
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

func TestKnownProfilesIncludeMultiSync(t *testing.T) {
	if !slices.Contains(KnownProfiles(), MultiSyncProfileName) {
		t.Errorf("KnownProfiles() = %v", KnownProfiles())
	}
}

func TestServiceNamesAndExcludeServices(t *testing.T) {
	infos := []containers.Info{{Service: "splice"}, {Service: "canton"}, {Service: "splice"}, {Service: ""}, {Service: "multi-sync-ready"}}
	names := serviceNames(infos)
	if !reflect.DeepEqual(names, []string{"canton", "multi-sync-ready", "splice"}) {
		t.Errorf("serviceNames = %v", names)
	}
	if got := excludeServices(names, MultiSyncOneShots()); !reflect.DeepEqual(got, []string{"canton", "splice"}) {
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
		{errors.New("boom"), ExitRuntimeFailure},
		{fmt.Errorf("timed out: %w", context.DeadlineExceeded), ExitTimeout},
	} {
		var errw bytes.Buffer
		state.Status = registry.StatusRunning
		if got := rerunBootstrap(context.Background(), &errw, &bootstrapRecorder{err: tc.err}, state); got != tc.want {
			t.Errorf("rerunBootstrap(%v) = %d, want %d", tc.err, got, tc.want)
		}
		if persisted, _ := registry.Read("rb"); persisted.Status != registry.StatusPartial {
			t.Errorf("status = %q, want partial", persisted.Status)
		}
		if !strings.Contains(errw.String(), "app-synchronizer bootstrap failed") {
			t.Errorf("stderr = %q", errw.String())
		}
	}
}

func seedMultiSyncInstance(t *testing.T, name string, status registry.Status) {
	t.Helper()
	seedRunningInstance(t, name)
	s, _ := registry.Read(name)
	s.SpliceVersion = "0.10.2"
	s.Profiles = []string{MultiSyncProfileName}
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
	if code != ExitSuccess {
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
				runUp: func(context.Context, Progress, *UpOptions) int {
					t.Fatal("must not fall back to up when containers exist")
					return ExitRuntimeFailure
				},
			}
			var out, errb bytes.Buffer
			if exit := RunStart(context.Background(), NewTextProgress(&out, &errb), &out, &errb, opts); exit != ExitSuccess {
				t.Fatalf("RunStart exit=%d, stderr=%s", exit, errb.String())
			}
			if !reflect.DeepEqual(started, []string{"canton"}) {
				t.Errorf("started %v", started)
			}
			if skipWait != (len(boot.started) == 0) {
				t.Errorf("skipWait=%v but bootstrap started %v", skipWait, boot.started)
			}
		})
	}
}
