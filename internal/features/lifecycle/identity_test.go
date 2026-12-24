package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

const capturedVersion = "0.10.6"

type warnRecorder struct {
	stepRecorder
	warned []string
}

func (r *warnRecorder) Warn(message string) { r.warned = append(r.warned, message) }

func testUpOptions(t *testing.T, name string, stub *composeRunnerStub) *UpOptions {
	t.Helper()
	projectDir := fakeSpliceProject(t)
	return &UpOptions{
		Name:          name,
		SkipPreflight: true,
		KnownProfiles: Feature().Profiles,
		FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
			return projectDir, nil
		},
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps { return stub },
	}
}

func seedRestored(t *testing.T, name, version, identity string) {
	t.Helper()
	isolateWithoutDocker(t)
	state := registry.NewState(name, version)
	state.Identity = identity
	state.Status = registry.StatusStopped
	state.ComposeProject = "canton-" + name
	if err := registry.Write(state); err != nil {
		t.Fatal(err)
	}
}

func assertIdentity(t *testing.T, step, name, identity string) {
	t.Helper()
	state, err := registry.Read(name)
	if err != nil {
		t.Fatalf("%s: %v", step, err)
	}
	if state.Identity != identity {
		t.Errorf("identity after %s = %q, want %q", step, state.Identity, identity)
	}
	overlay, err := os.ReadFile(filepath.Join(registry.DataDirFor(name), OverlayEnvFile))
	if err != nil {
		t.Fatalf("%s: %v", step, err)
	}
	if want := "\nPARTY_HINT=" + splice.PartyHintFor(identity) + "\n"; !strings.Contains(string(overlay), want) {
		t.Errorf("overlay.env after %s does not contain %q:\n%s", step, want, overlay)
	}
}

func TestIdentity_SurvivesTheLifecycleOfARestoredInstance(t *testing.T) {
	const name, identity = "ci-2", "ci-main"
	seedRestored(t, name, splice.LatestAlias, identity)
	results := runRealUpWithFakes(t)
	ctx := context.Background()
	var out bytes.Buffer
	existing := func(context.Context, string) ([]containers.Info, error) {
		return []containers.Info{{Service: "canton", State: "exited"}}, nil
	}
	noop := func(context.Context) error { return nil }

	steps := []struct {
		name string
		run  func() int
	}{
		{"up", func() int { return runUp(ctx, progress.NopProgress{}, &UpOptions{Name: name}) }},
		{"stop", func() int {
			return RunStop(ctx, &out, &out, &StopOptions{Name: name, NewRunner: fakeStopper(noop)})
		}},
		{"start", func() int {
			return RunStart(ctx, progress.NopProgress{}, &out, &out, &StartOptions{
				Name: name, listContainers: existing, NewRunner: fakeStarter(starterFn{start: noop, wait: noop}),
				runUp: func(context.Context, progress.Progress, *UpOptions) int {
					t.Error("start recreated containers that already have the party hints")
					return exitcode.ExitRuntimeFailure
				},
			})
		}},
		{"restart", func() int {
			return RunRestart(ctx, &out, &out, &RestartOptions{Name: name, NewRunner: okRestarter(nil, nil)})
		}},
		{"down", func() int {
			return RunDown(ctx, &out, &out, &DownOptions{
				Name: name,
				NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
					return downerFn(noop)
				},
			})
		}},
		{"start without containers", func() int {
			return RunStart(ctx, progress.NopProgress{}, &out, &out, &StartOptions{
				Name: name, listContainers: func(context.Context, string) ([]containers.Info, error) { return nil, nil }, runUp: runUp,
			})
		}},
		{"recreate", func() int {
			hub := stream.New()
			defer hub.Close()
			realRecreateWork(ctx, hub, name, splice.LatestAlias)
			return exitcode.ExitSuccess
		}},
	}
	for _, step := range steps {
		if code := step.run(); code != exitcode.ExitSuccess {
			t.Fatalf("%s = %d\n%s", step.name, code, out.String())
		}
		select {
		case got := <-results:
			if got.code != exitcode.ExitSuccess {
				t.Fatalf("up in %s = %d\n%s", step.name, got.code, got.output)
			}
		default:
		}
		assertIdentity(t, step.name, name, identity)
	}
}

func TestRunUp_NewInstanceHasNoIdentityOfItsOwn(t *testing.T) {
	isolateWithoutDocker(t)
	if code, output := runUpWithStub(t, "plain", &composeRunnerStub{}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d\n%s", code, output)
	}
	if s := readState(t, "plain"); s.Identity != "" {
		t.Errorf("identity = %q, want none", s.Identity)
	}
	overlay, err := os.ReadFile(filepath.Join(registry.DataDirFor("plain"), OverlayEnvFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(overlay), "\nPARTY_HINT=plain-localparty-1\n") {
		t.Errorf("overlay.env = %s", overlay)
	}
}

func TestOverlayEnv_UsesTheIdentityInEveryAdapter(t *testing.T) {
	for _, major := range []string{"0.5", "0.6", "0.7", "0.8", "0.9", "0.10", "0.11", "0.12"} {
		adapter, err := adapterFor(splice.Version{Major: major})
		if err != nil {
			t.Fatal(err)
		}
		env := adapter.OverlayEnv(splice.InstanceParams{Name: "ci-2", Identity: "ci-main"})
		if env["PARTY_HINT"] != "ci_main-localparty-1" || env["DOCKER_NETWORK"] != "ci-2" {
			t.Errorf("%s: PARTY_HINT = %q, DOCKER_NETWORK = %q", major, env["PARTY_HINT"], env["DOCKER_NETWORK"])
		}
	}
}

func restoredAs(name, identity string) func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
	return func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		state := registry.NewState(name, capturedVersion)
		state.Identity = identity
		state.Status = registry.StatusStopped
		state.ComposeProject = "canton-" + name
		return state, nil, startLoad()
	}
}

func restoreAs(t *testing.T, name, identity string) {
	t.Helper()
	if err := RestoreState(name, restoredAs(name, identity)); err != nil {
		t.Fatal(err)
	}
}

func TestStartAndRestart_RecreateContainersThatHaveOtherPartyHints(t *testing.T) {
	const name, identity = "clone", "demo"
	up := func(t *testing.T, stub *composeRunnerStub, want int) {
		t.Helper()
		opts := testUpOptions(t, name, stub)
		opts.Version = capturedVersion
		rec := &stepRecorder{}
		if code := RunUp(context.Background(), rec, opts); code != want {
			t.Fatalf("up = %d, want %d; failed %s: %s: %v", code, want, rec.failed, rec.summary, rec.cause)
		}
	}
	for _, tc := range []struct {
		name    string
		between func(t *testing.T)
	}{
		{"right after the restore", func(*testing.T) {}},
		{"after an up that could not start every service", func(t *testing.T) {
			up(t, &composeRunnerStub{upErr: errors.New("canton did not start")}, exitcode.ExitRuntimeFailure)
		}},
		{"after a failed up and the same restore again", func(t *testing.T) {
			up(t, &composeRunnerStub{upErr: errors.New("pull access denied")}, exitcode.ExitRuntimeFailure)
			restoreAs(t, name, identity)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateWithoutDocker(t)
			stubProjectContainers(t)
			up(t, &composeRunnerStub{}, exitcode.ExitSuccess)
			if err := MarkStatus(readState(t, name), registry.StatusStopped); err != nil {
				t.Fatal(err)
			}
			restoreAs(t, name, identity)
			tc.between(t)
			requireContainersNotReused(t, name)

			up(t, &composeRunnerStub{}, exitcode.ExitSuccess)
			assertIdentity(t, "up", name, identity)
			restarted := false
			var out bytes.Buffer
			if code := RunRestart(context.Background(), &out, &out, &RestartOptions{Name: name, NewRunner: okRestarter(&restarted, nil)}); code != exitcode.ExitSuccess || !restarted {
				t.Errorf("restart after up = %d, restarted = %v: %s", code, restarted, out.String())
			}
			requireContainerRestartAllowed(t, name)
		})
	}
}

func requireContainersNotReused(t *testing.T, name string) {
	t.Helper()
	existing := []containers.Info{{Service: "canton", State: "exited"}}
	noop := func(context.Context) error { return nil }
	notUp := "\"" + name + "\" has not been up since a snapshot was loaded into it"
	for _, listed := range [][]containers.Info{existing, nil} {
		var out, errw bytes.Buffer
		var up *UpOptions
		code := RunStart(context.Background(), progress.NopProgress{}, &out, &errw, &StartOptions{
			Name:           name,
			listContainers: func(context.Context, string) ([]containers.Info, error) { return listed, nil },
			NewRunner: fakeStarter(starterFn{wait: noop, start: func(context.Context) error {
				t.Error("start reused the containers")
				return nil
			}}),
			runUp: func(_ context.Context, _ progress.Progress, o *UpOptions) int {
				up = o
				release, err := registry.Lock(o.Name)
				if err != nil {
					t.Errorf("start still holds the instance when it runs up: %v", err)
					return exitcode.ExitUserError
				}
				release()
				return exitcode.ExitSuccess
			},
		})
		if code != exitcode.ExitSuccess || up == nil || up.Name != name || up.Version != capturedVersion {
			t.Fatalf("RunStart = %d, up = %+v; %s", code, up, errw.String())
		}
		if want := notUp + " — running localnet up to create or replace its containers...\n"; out.String() != want {
			t.Errorf("start of %d containers says %q, want %q", len(listed), out.String(), want)
		}
	}

	refusal := notUp + ", so its containers may be missing or out of date. Run `localnet up " + name + "` to create or replace them"
	var out, errw bytes.Buffer
	restarted := false
	code := RunRestart(context.Background(), &out, &errw, &RestartOptions{Name: name, NewRunner: okRestarter(&restarted, nil)})
	if code != exitcode.ExitUserError || restarted || errw.String() != refusal+"\n" {
		t.Errorf("RunRestart = %d, restarted = %v, stderr = %q", code, restarted, errw.String())
	}
	requireContainerRestart(t, name, http.StatusConflict, ErrCodeRecreateRequired, refusal)

	upOpts := stubStartPath(t, existing)
	resp, err := http.Post(stopStartMux(t).URL+"/api/instances/"+name+"/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("start over HTTP = %d, want 202", resp.StatusCode)
	}
	select {
	case <-upOpts:
	case <-time.After(5 * time.Second):
		t.Fatal("bring-up never ran")
	}
	waitJobsDrain(t, 5*time.Second)
}

func requireContainerRestart(t *testing.T, name string, status int, code, refusal string) {
	t.Helper()
	resp, err := http.Post(servingMux(t).URL+"/api/instances/"+name+"/containers/"+name+"-splice/restart", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body httpjson.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status || body.Code != code || body.Error != refusal {
		t.Errorf("container restart over HTTP = %d %+v, want %d %s %q", resp.StatusCode, body, status, code, refusal)
	}

	cmd := ContainerCommand()
	var out, errw bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errw)
	cmd.SetArgs([]string{"restart", name, "splice"})
	err = cmd.Execute()
	want := refusal
	switch code {
	case ErrCodeInstanceBusy:
		want = "is busy (another canton-devkit op holds the lock"
	case "DOCKER_PROBE_FAILED":
		want = "docker"
	}
	if err == nil || !strings.Contains(errw.String(), want) {
		t.Errorf("container restart: %v, stderr %q, want %q", err, errw.String(), want)
	}
}

func requireContainerRestartAllowed(t *testing.T, name string) {
	t.Helper()
	requireContainerRestart(t, name, http.StatusServiceUnavailable, "DOCKER_PROBE_FAILED", "could not query docker")
}
