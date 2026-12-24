package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

func TestStart_GoesThroughUpUntilTheServicesRanOnTheLoadedDatabase(t *testing.T) {
	const name = "ci-2"
	upAs := func(t *testing.T, version string, profiles ...string) {
		t.Helper()
		opts := testUpOptions(t, name, &composeRunnerStub{})
		opts.Version, opts.Profiles = version, profiles
		opts.KnownProfiles = append(opts.KnownProfiles, multiSyncProfile)
		rec := &stepRecorder{}
		if code := RunUp(context.Background(), rec, opts); code != exitcode.ExitSuccess {
			t.Fatalf("up = %d, failed %s: %s: %v", code, rec.failed, rec.summary, rec.cause)
		}
		if err := MarkStatus(readState(t, name), registry.StatusStopped); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		load func(t *testing.T)
	}{
		{"a restore of another Splice version", func(t *testing.T) {
			upAs(t, "0.10.5")
			restoreAs(t, name, name)
		}},
		{"a restore of another topology", func(t *testing.T) {
			upAs(t, capturedVersion, multiSyncProfile)
			restoreAs(t, name, name)
		}},
		{"a restore after a load that failed", func(t *testing.T) {
			upAs(t, capturedVersion)
			failed := errors.New("psql restore failed")
			if err := RestoreState(name, func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
				return nil, nil, errors.Join(startLoad(), failed)
			}); !errors.Is(err, failed) {
				t.Fatal(err)
			}
			restoreAs(t, name, name)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateWithoutDocker(t)
			stubProjectContainers(t)
			tc.load(t)
			requireContainersNotReused(t, name)

			stub := &composeRunnerStub{}
			rec := &stepRecorder{}
			if code := RunUp(context.Background(), rec, testUpOptions(t, name, stub)); code != exitcode.ExitSuccess || stub.upCalls != 1 {
				t.Fatalf("up = %d, %d starts, failed %s: %s: %v", code, stub.upCalls, rec.failed, rec.summary, rec.cause)
			}
			if s := readState(t, name); s.RecreateContainers || s.RestorePending {
				t.Errorf("after up: recreate %v, pending %v", s.RecreateContainers, s.RestorePending)
			}
			requireContainerRestartAllowed(t, name)
		})
	}
}

func TestUp_AnInterruptedStartAfterARestoreIsNotRunningUntilUpFinishesIt(t *testing.T) {
	const name = "ci-2"
	isolateWithoutDocker(t)
	seedInstance(t, name, capturedVersion, map[string]int{}, registry.StatusStopped)
	restoreAs(t, name, "ci-main")
	interrupted := &stepRecorder{}
	if code := RunUp(context.Background(), interrupted, testUpOptions(t, name, &composeRunnerStub{upErr: errors.New("signal: killed")})); code != exitcode.ExitRuntimeFailure || interrupted.failed != progress.StepStartServices {
		t.Fatalf("up = %d, failed %s: %v", code, interrupted.failed, interrupted.cause)
	}

	var healthy []containers.Info
	for _, service := range CoreServicesFor(capturedVersion) {
		healthy = append(healthy, containers.Info{Service: service, State: "running", Health: "healthy"})
	}
	prevList, prevReconcile, prevStop := listProjectContainers, reconcileContainersList, stopProjectContainers
	t.Cleanup(func() {
		listProjectContainers, reconcileContainersList, stopProjectContainers = prevList, prevReconcile, prevStop
	})
	listProjectContainers = func(context.Context, string) ([]containers.Info, error) { return healthy, nil }
	reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) { return containerHealth(healthy), nil }
	stub := &composeRunnerStub{}
	stops := 0
	stopProjectContainers = func(context.Context, string) error {
		if stub.upCalls != 0 {
			t.Error("the old containers were stopped after the new ones had started")
		}
		stops++
		return nil
	}

	ReconcileOne(context.Background(), name)
	if s := readState(t, name); s.Status != registry.StatusPartial || !s.RecreateContainers {
		t.Errorf("status %s, recreate %v", s.Status, s.RecreateContainers)
	}
	requireContainersNotReused(t, name)

	rec := &stepRecorder{}
	if code := RunUp(context.Background(), rec, testUpOptions(t, name, stub)); code != exitcode.ExitSuccess || stops != 1 || stub.upCalls != 1 {
		t.Fatalf("up = %d, %d stops, %d starts, failed %s: %s: %v", code, stops, stub.upCalls, rec.failed, rec.summary, rec.cause)
	}
	if s := readState(t, name); s.Status != registry.StatusRunning || s.RecreateContainers {
		t.Errorf("after up: status %s, recreate %v", s.Status, s.RecreateContainers)
	}
}

func TestRestoredInstance_RunsWithoutTheOneItsSnapshotCameFrom(t *testing.T) {
	const source, clone = "ci-a", "ci-b"
	isolateWithoutDocker(t)
	stubProjectContainers(t)
	ctx := context.Background()
	up := testUpOptions(t, source, &composeRunnerStub{})
	up.Version = capturedVersion
	if code := RunUp(ctx, &stepRecorder{}, up); code != exitcode.ExitSuccess {
		t.Fatalf("up %s = %d", source, code)
	}
	captured := readState(t, source)
	cloneUp := testUpOptions(t, clone, &composeRunnerStub{})
	cloneUp.Version = capturedVersion
	if code := RunUp(ctx, &stepRecorder{}, cloneUp); code != exitcode.ExitSuccess {
		t.Fatalf("up %s = %d", clone, code)
	}

	var out bytes.Buffer
	noop := func(context.Context) error { return nil }
	if code := RunStop(ctx, &out, &out, &StopOptions{Name: clone, NewRunner: fakeStopper(noop)}); code != exitcode.ExitSuccess {
		t.Fatalf("stop = %d: %s", code, out.String())
	}
	restore := func() {
		if err := RestoreState(clone, func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
			state := *captured
			state.Name, state.Identity, state.ComposeProject = clone, source, "canton-"+clone
			state.Status = registry.StatusStopped
			return &state, nil, startLoad()
		}); err != nil {
			t.Fatal(err)
		}
	}
	restore()
	if code := RunUp(ctx, &stepRecorder{}, testUpOptions(t, clone, &composeRunnerStub{})); code != exitcode.ExitSuccess {
		t.Fatalf("up %s after the restore = %d", clone, code)
	}
	if code := RunStop(ctx, &out, &out, &StopOptions{Name: clone, NewRunner: fakeStopper(noop)}); code != exitcode.ExitSuccess {
		t.Fatalf("stop = %d: %s", code, out.String())
	}
	restore()
	if code := RunStart(ctx, progress.NopProgress{}, &out, &out, &StartOptions{
		Name: clone, NewRunner: fakeStarter(starterFn{start: noop, wait: noop}),
		listContainers: func(context.Context, string) ([]containers.Info, error) {
			return []containers.Info{{Service: "canton", State: "exited"}}, nil
		},
		runUp: func(context.Context, progress.Progress, *UpOptions) int {
			t.Error("start recreated containers that fit the database")
			return exitcode.ExitRuntimeFailure
		},
	}); code != exitcode.ExitSuccess {
		t.Fatalf("start = %d: %s", code, out.String())
	}
	if code := RunRemove(ctx, &out, &out, &RemoveOptions{Name: source, Force: true, NewRunner: nilDowner()}); code != exitcode.ExitSuccess {
		t.Fatalf("remove %s = %d: %s", source, code, out.String())
	}

	var composeFiles, envFiles []string
	if code := RunRestart(ctx, &out, &out, &RestartOptions{
		Name: clone,
		NewRunner: func(_ string, files, env, _ []string, _ string, _ io.Writer) composeRestarter {
			composeFiles, envFiles = files, env
			return okRestarter(nil, nil)("", nil, nil, nil, "", nil)
		},
	}); code != exitcode.ExitSuccess || len(composeFiles) == 0 || len(envFiles) == 0 {
		t.Fatalf("restart = %d with compose files %v, env files %v: %s", code, composeFiles, envFiles, out.String())
	}
	for _, path := range append(composeFiles, envFiles...) {
		if _, err := os.Stat(path); filepath.IsAbs(path) && err != nil {
			t.Errorf("restart uses a file that is gone: %v", err)
		}
	}
}

func TestPendingRestore_IsShownStoppedAndRemovedLikeAnyInstance(t *testing.T) {
	isolateWithoutDocker(t)
	seedInstance(t, "demo", capturedVersion, map[string]int{}, registry.StatusStopped)
	failed := errors.New("psql restore failed")
	if err := RestoreState("demo", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		return nil, nil, errors.Join(startLoad(), failed)
	}); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	requirePending := func(after string) {
		t.Helper()
		if s := readState(t, "demo"); !s.RestorePending || s.Status != registry.StatusStopped {
			t.Errorf("after %s: pending %v, status %s", after, s.RestorePending, s.Status)
		}
	}
	requireContainerRestart(t, "demo", http.StatusConflict, ErrCodeRestorePending, errRestorePending("demo").Error())

	ctx := context.Background()
	var out, errw bytes.Buffer
	if code := RunList(ctx, &out, &errw, &ListOptions{Format: "json"}); code != exitcode.ExitSuccess || !strings.Contains(out.String(), `"status": "stopped"`) {
		t.Errorf("list = %d: %s%s", code, out.String(), errw.String())
	}
	out.Reset()
	if code := RunStatus(ctx, &out, &errw, &StatusOptions{Name: "demo", Format: "json", NoLive: true}); code != exitcode.ExitSuccess || !strings.Contains(out.String(), `"status": "stopped"`) {
		t.Errorf("status = %d: %s%s", code, out.String(), errw.String())
	}
	prevList := reconcileContainersList
	t.Cleanup(func() { reconcileContainersList = prevList })
	var stopped []ContainerHealth
	for _, service := range coreServicesFor(capturedVersion) {
		stopped = append(stopped, ContainerHealth{Service: service, State: "exited"})
	}
	for _, probed := range [][]ContainerHealth{nil, stopped} {
		reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) { return probed, nil }
		if _, _, changed := ReconcileOne(ctx, "demo"); changed {
			t.Error("the reconciler changed the record")
		}
		requirePending("the reconciler")
	}
	if code := runDownCommand(ctx, &out, &errw, downCommandOptions{Name: "demo"}); code != exitcode.ExitSuccess {
		t.Errorf("down = %d: %s", code, errw.String())
	}
	requirePending("down")
	if code := RunRemove(ctx, &out, &errw, &RemoveOptions{Name: "demo", NewRunner: nilDowner()}); code != exitcode.ExitSuccess {
		t.Errorf("remove = %d: %s", code, errw.String())
	}
	requireNoRecord(t, "demo")
}

func TestPendingRestore_IsNotRunningWhenItsContainersAre(t *testing.T) {
	isolateWithoutDocker(t)
	seedInstance(t, "demo", capturedVersion, map[string]int{}, registry.StatusStopped)
	failed := errors.New("psql restore failed")
	if err := RestoreState("demo", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		return nil, nil, errors.Join(startLoad(), failed)
	}); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	var healthy []ContainerHealth
	for _, service := range CoreServicesFor(capturedVersion) {
		healthy = append(healthy, ContainerHealth{Service: service, State: "running", Health: "healthy"})
	}
	prevList := reconcileContainersList
	t.Cleanup(func() { reconcileContainersList = prevList })
	reconcileContainersList = func(context.Context, string) ([]ContainerHealth, error) { return healthy, nil }

	ReconcileOne(context.Background(), "demo")
	if s := readState(t, "demo"); s.Status != registry.StatusPartial || !s.RestorePending || s.RecreateContainers {
		t.Errorf("status %s, pending %v, recreate %v", s.Status, s.RestorePending, s.RecreateContainers)
	}

	refusal := errRestorePending("demo").Error()
	var out, errw bytes.Buffer
	if code := RunStart(context.Background(), progress.NopProgress{}, &out, &errw, &StartOptions{Name: "demo"}); code != exitcode.ExitUserError || errw.String() != refusal+"\n" {
		t.Errorf("start = %d: %s%s", code, out.String(), errw.String())
	}
	resp, err := http.Post(stopStartMux(t).URL+"/api/instances/demo/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), string(ErrCodeRestorePending)) {
		t.Errorf("start over HTTP = %d %s %v", resp.StatusCode, body, err)
	}
}
