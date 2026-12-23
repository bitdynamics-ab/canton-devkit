package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

func TestRunUp_RejectsConcurrentSameNameOp(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	name := "dup-test"

	release, err := registry.Lock(name)
	if err != nil {
		t.Fatalf("setup Lock: %v", err)
	}
	defer release()

	var out, errBuf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	code := RunUp(ctx, &progress.TextProgress{OutW: &out, ErrW: &errBuf}, &UpOptions{Name: name})

	if code != exitcode.ExitUserError {
		t.Errorf("expected ExitUserError (%d), got %d\nstdout=%q\nstderr=%q",
			exitcode.ExitUserError, code, out.String(), errBuf.String())
	}
	stderrText := errBuf.String()
	if !strings.Contains(stderrText, "busy") && !strings.Contains(stderrText, "lock") {
		t.Errorf("expected 'busy' or 'lock' in stderr, got %q", stderrText)
	}
}

func TestRunUp_HappyPath_FakeDriven(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	projectDir := fakeSpliceProject(t)

	stub := &composeRunnerStub{}
	opts := &UpOptions{
		Name:          "happy",
		Version:       splice.LatestAlias,
		SkipPreflight: true,
		FetchFn: func(_ context.Context, _ splice.Version, _ string, _ io.Writer) (string, error) {
			return projectDir, nil
		},
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
			return stub
		},
	}

	var out, errBuf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	code := RunUp(ctx, &progress.TextProgress{OutW: &out, ErrW: &errBuf}, opts)
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\nstdout=%q\nstderr=%q",
			code, out.String(), errBuf.String())
	}

	if stub.upCalls != 1 {
		t.Errorf("compose Up called %d times, want 1", stub.upCalls)
	}
	if stub.waitCalls != 1 {
		t.Errorf("compose WaitForHealthy called %d times, want 1", stub.waitCalls)
	}
	if stub.firstCall != "Up" {
		t.Errorf("first runner call = %q, want %q (Wait before Up would deadlock under real docker)",
			stub.firstCall, "Up")
	}

	state, err := registry.Read("happy")
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	if state.Status != registry.StatusRunning {
		t.Errorf("state.Status = %q, want %q", state.Status, registry.StatusRunning)
	}
	for _, k := range []string{"app_user_ui", "app_provider_ui", "sv_ui", "swagger_ui", "postgres"} {
		if p, ok := state.Ports[k]; !ok || p <= 0 {
			t.Errorf("state.Ports[%q] = %d (ok=%v); expected non-zero", k, p, ok)
		}
	}
	if len(state.Credentials) != 3 {
		t.Errorf("state.Credentials length = %d, want 3", len(state.Credentials))
	}
}

func TestRunUp_RefusesAlreadyRunning(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	const name = "already-up"
	seeded := registry.NewState(name, "0.6.4")
	seeded.Status = registry.StatusRunning
	seeded.ComposeProject = "canton-" + name
	seeded.Ports = map[string]int{"app_user_ui": 12345}
	if err := registry.Write(seeded); err != nil {
		t.Fatalf("seed running instance: %v", err)
	}
	stubProjectContainers(t, "canton", "splice")

	stub := &composeRunnerStub{}
	var out, errBuf bytes.Buffer
	code := RunUp(context.Background(),
		&progress.TextProgress{OutW: &out, ErrW: &errBuf},
		&UpOptions{
			Name:          name,
			Version:       splice.LatestAlias,
			SkipPreflight: true,
			FetchFn: func(_ context.Context, _ splice.Version, _ string, _ io.Writer) (string, error) {
				return t.TempDir(), nil
			},
			NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
				return stub
			},
		})

	if code != exitcode.ExitUserError {
		t.Fatalf("RunUp on a running instance = %d, want ExitUserError; stderr=%q", code, errBuf.String())
	}
	if stub.upCalls != 0 {
		t.Errorf("compose Up called %d times, want 0 (must refuse before touching docker)", stub.upCalls)
	}
	s, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	if s.Status != registry.StatusRunning {
		t.Errorf("Status = %q, want %q (guard must not overwrite live state)", s.Status, registry.StatusRunning)
	}
	if s.Ports["app_user_ui"] != 12345 {
		t.Errorf("Ports[app_user_ui] = %d, want 12345 (live state was clobbered)", s.Ports["app_user_ui"])
	}
}

func seedStoppedWithAliases(t *testing.T, name string) {
	t.Helper()
	seedInstance(t, name, splice.LatestAlias, map[string]int{}, registry.StatusStopped)
	state, err := registry.Read(name)
	if err != nil {
		t.Fatalf("read seeded state: %v", err)
	}
	state.Parties = map[string]registry.PartyRef{"bob": {Alias: "bob", PartyID: "bob::1220ab", Role: "app-user"}}
	state.Tokens = map[string]registry.TokenRef{"GOLD": {Symbol: "GOLD", InstrumentID: "GOLD", IssuerParty: "bob::1220ab"}}
	if err := registry.Write(state); err != nil {
		t.Fatalf("write seeded aliases: %v", err)
	}
}

func assertAliasesKept(t *testing.T, name string) {
	t.Helper()
	state, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	if state.Status != registry.StatusRunning {
		t.Errorf("Status = %q, want %q", state.Status, registry.StatusRunning)
	}
	if state.Parties["bob"].PartyID != "bob::1220ab" || state.Tokens["GOLD"].IssuerParty != "bob::1220ab" {
		t.Errorf("aliases after up: parties %v, tokens %v", state.Parties, state.Tokens)
	}
}

func TestRunUp_KeepsPartyAndTokenAliases(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	const name = "aliases"
	seedStoppedWithAliases(t, name)
	results := runRealUpWithFakes(t)

	runUp(context.Background(), progress.NopProgress{}, &UpOptions{Name: name})

	if got := <-results; got.code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\n%s", got.code, got.output)
	}
	assertAliasesKept(t, name)
}

func fakeSpliceProject(t *testing.T) string {
	t.Helper()
	projectDir := t.TempDir()
	envDir := filepath.Join(projectDir, "env")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatalf("mkdir env: %v", err)
	}
	envFiles := map[string]string{
		"sv-auth-on.env":           "AUTH_SV_VALIDATOR_USER_NAME=sv-user\nAUTH_SV_AUDIENCE=sv-aud\n",
		"app-provider-auth-on.env": "AUTH_APP_PROVIDER_VALIDATOR_USER_NAME=ap-user\nAUTH_APP_PROVIDER_AUDIENCE=ap-aud\n",
		"app-user-auth-on.env":     "AUTH_APP_USER_VALIDATOR_USER_NAME=au-user\nAUTH_APP_USER_AUDIENCE=au-aud\n",
	}
	for name, body := range envFiles {
		if err := os.WriteFile(filepath.Join(envDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return projectDir
}

func seedStaleRunning(t *testing.T, name string, live []containers.Info, probeErr error) {
	t.Helper()
	seeded := registry.NewState(name, splice.LatestAlias)
	seeded.Status = registry.StatusRunning
	seeded.ComposeProject = "canton-" + name
	if err := registry.Write(seeded); err != nil {
		t.Fatalf("seed running instance: %v", err)
	}
	prev := listProjectContainers
	t.Cleanup(func() { listProjectContainers = prev })
	listProjectContainers = func(_ context.Context, project string) ([]containers.Info, error) {
		if project != seeded.ComposeProject {
			t.Errorf("listed containers of project %q, want %q", project, seeded.ComposeProject)
		}
		return live, probeErr
	}
}

func runUpWithStub(t *testing.T, name string, stub *composeRunnerStub) (int, string) {
	t.Helper()
	return runUpVersionWithStub(t, name, splice.LatestAlias, stub)
}

func runUpVersionWithStub(t *testing.T, name, version string, stub *composeRunnerStub) (int, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := runUpWithProgress(t, name, version, &progress.TextProgress{OutW: &out, ErrW: &errBuf}, stub)
	return code, out.String() + errBuf.String()
}

func runUpWithProgress(t *testing.T, name, version string, prog progress.Progress, stub *composeRunnerStub) int {
	t.Helper()
	projectDir := fakeSpliceProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return RunUp(ctx, prog, &UpOptions{
		Name:          name,
		Version:       version,
		SkipPreflight: true,
		FetchFn: func(_ context.Context, _ splice.Version, _ string, _ io.Writer) (string, error) {
			return projectDir, nil
		},
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
			return stub
		},
	})
}

func TestRunUp_StaleRunningEntryIsReconciledAgainstDocker(t *testing.T) {
	cases := []struct {
		name string
		live []containers.Info
	}{
		{"no-containers", nil},
		{"only-exited", []containers.Info{
			{Service: "canton", State: "exited"},
			{Service: "splice", State: "dead"},
			{Service: "postgres", State: "created"},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			name := "stale-" + c.name
			seedStaleRunning(t, name, c.live, nil)

			stub := &composeRunnerStub{}
			code, output := runUpWithStub(t, name, stub)
			if code != exitcode.ExitSuccess {
				t.Fatalf("RunUp over a stale running entry = %d, want exitcode.ExitSuccess\n%s", code, output)
			}
			if stub.upCalls != 1 {
				t.Errorf("compose Up called %d times, want 1", stub.upCalls)
			}
			if !strings.Contains(output, "treating it as stopped") {
				t.Errorf("output does not warn about the stale entry:\n%s", output)
			}
			s, err := registry.Read(name)
			if err != nil {
				t.Fatalf("registry.Read: %v", err)
			}
			if s.Status != registry.StatusRunning {
				t.Errorf("Status = %q, want %q", s.Status, registry.StatusRunning)
			}
		})
	}
}

func busyPortBase(t *testing.T) int {
	t.Helper()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taken.Close() })
	busy := taken.Addr().(*net.TCPAddr).Port
	base := busy - len(uiports.EnvVars()) + 1
	if base < uiports.MinBase || busy == 65535 {
		t.Skipf("ephemeral port %d leaves no room for a port base", busy)
	}
	return base
}

func TestRunUp_BusyPortsKeepTheRecordedPorts(t *testing.T) {
	recorded := map[string]int{
		"app_user_ui": 21000, "app_provider_ui": 21001, "sv_ui": 21002, "swagger_ui": 21003, "postgres": 21004,
	}
	for _, c := range []struct {
		name  string
		prior map[string]int
	}{
		{"known instance", recorded},
		{"new instance", map[string]int{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			if len(c.prior) > 0 {
				prior := registry.NewState("busy", "0.6.4")
				prior.Status = registry.StatusStopped
				prior.Ports = maps.Clone(c.prior)
				if err := registry.Write(prior); err != nil {
					t.Fatal(err)
				}
			}

			projectDir := fakeSpliceProject(t)
			var out bytes.Buffer
			code := RunUp(context.Background(), &progress.TextProgress{OutW: &out, ErrW: &out}, &UpOptions{
				Name:          "busy",
				Version:       "0.6.4",
				PortBase:      busyPortBase(t),
				SkipPreflight: true,
				FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
					return projectDir, nil
				},
			})
			if code != exitcode.ExitPreflightFail {
				t.Fatalf("RunUp = %d, want %d\n%s", code, exitcode.ExitPreflightFail, out.String())
			}

			got, err := registry.Read("busy")
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(got.Ports, c.prior) {
				t.Errorf("Ports = %v, want %v", got.Ports, c.prior)
			}
			if got.Status != registry.StatusFailed {
				t.Errorf("Status = %q, want %q", got.Status, registry.StatusFailed)
			}
		})
	}
}

func TestRunUp_RunningEntryStillRefusedWhenDockerCannotTell(t *testing.T) {
	cases := []struct {
		name     string
		live     []containers.Info
		probeErr error
	}{
		{"paused", []containers.Info{{Service: "canton", State: "paused"}, {Service: "splice", State: "exited"}}, nil},
		{"restarting", []containers.Info{{Service: "splice", State: "restarting"}}, nil},
		{"probe-error", nil, errors.New("Cannot connect to the Docker daemon")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			name := "live-" + c.name
			seedStaleRunning(t, name, c.live, c.probeErr)

			stub := &composeRunnerStub{}
			code, output := runUpWithStub(t, name, stub)
			if code != exitcode.ExitUserError {
				t.Fatalf("RunUp = %d, want exitcode.ExitUserError\n%s", code, output)
			}
			if stub.upCalls != 0 {
				t.Errorf("compose Up called %d times, want 0", stub.upCalls)
			}
			if !strings.Contains(output, "already running") {
				t.Errorf("output does not explain the refusal:\n%s", output)
			}
		})
	}
}

func TestRunUp_StopsTheContainersLeftByAnUnfinishedOperation(t *testing.T) {
	services := func(splice containers.Info) []containers.Info {
		return []containers.Info{
			{Service: "canton", State: "running", Health: "healthy"},
			{Service: "postgres", State: "running", Health: "healthy"},
			{Service: "nginx", State: "running", Health: "healthy"},
			splice,
		}
	}
	healthy := services(containers.Info{Service: "splice", State: "running", Health: "healthy"})
	degraded := services(containers.Info{Service: "splice", State: "running", Health: "unhealthy"})
	exited := []containers.Info{{Service: "canton", State: "exited", ExitCode: 137}}
	withOneShots := append(slices.Clone(healthy),
		containers.Info{Service: multiSyncStartupService, State: "exited"},
		containers.Info{Service: multiSyncReadyService, State: "exited"})
	multiSync := []string{multiSyncProfile}

	cases := []struct {
		name         string
		status       registry.Status
		profiles     []string
		bootstrapped bool
		live         []containers.Info
		probeErr     error
		stopErr      error
		want         int
		stops        bool
	}{
		{name: "creating", status: registry.StatusCreating, live: healthy, want: exitcode.ExitSuccess, stops: true},
		{name: "failed", status: registry.StatusFailed, live: healthy, want: exitcode.ExitSuccess, stops: true},
		{name: "stopping", status: registry.StatusStopping, live: healthy, want: exitcode.ExitSuccess, stops: true},
		{name: "partial", status: registry.StatusPartial, live: degraded, want: exitcode.ExitSuccess, stops: true},
		{name: "partial but every service is healthy", status: registry.StatusPartial, live: healthy, want: exitcode.ExitUserError},
		{name: "partial and the synchronizer bootstrap never ran", status: registry.StatusPartial, profiles: multiSync, live: healthy, want: exitcode.ExitSuccess, stops: true},
		{name: "partial but the synchronizer bootstrap finished", status: registry.StatusPartial, profiles: multiSync, live: withOneShots, want: exitcode.ExitUserError},
		{name: "partial but the one-shots were pruned after the bootstrap", status: registry.StatusPartial, profiles: multiSync, bootstrapped: true, live: healthy, want: exitcode.ExitUserError},
		{name: "running", status: registry.StatusRunning, live: healthy, want: exitcode.ExitUserError},
		{name: "running with an unhealthy service", status: registry.StatusRunning, live: degraded, want: exitcode.ExitUserError},
		{name: "failed with no live container", status: registry.StatusFailed, live: exited, want: exitcode.ExitSuccess},
		{name: "failed and Docker cannot tell", status: registry.StatusFailed, probeErr: errors.New("no daemon"), want: exitcode.ExitSuccess},
		{name: "stopped", status: registry.StatusStopped, live: healthy, want: exitcode.ExitSuccess},
		{name: "stop fails", status: registry.StatusFailed, live: healthy, stopErr: errors.New("compose down failed"), want: exitcode.ExitRuntimeFailure, stops: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			const name = "unfinished"
			seedStaleRunning(t, name, tc.live, tc.probeErr)
			state, err := registry.Read(name)
			if err != nil {
				t.Fatal(err)
			}
			state.Parties = map[string]registry.PartyRef{"alice": {}}
			state.Profiles = tc.profiles
			state.SynchronizersBootstrapped = tc.bootstrapped
			if err := MarkStatus(state, tc.status); err != nil {
				t.Fatal(err)
			}

			stub := &composeRunnerStub{}
			var stopped []string
			prev := stopProjectContainers
			t.Cleanup(func() { stopProjectContainers = prev })
			stopProjectContainers = func(_ context.Context, project string) error {
				if stub.upCalls > 0 {
					t.Error("stopped the containers after starting new ones")
				}
				if files, _ := filepath.Glob(filepath.Join(registry.DataDirFor(name), "*.yaml")); len(files) > 0 {
					t.Errorf("wrote %v under running containers", files)
				}
				stopped = append(stopped, project)
				return tc.stopErr
			}

			code, output := runUpWithStub(t, name, stub)
			if code != tc.want {
				t.Fatalf("RunUp = %d, want %d\n%s", code, tc.want, output)
			}
			var want []string
			if tc.stops {
				want = []string{"canton-" + name}
			}
			if !slices.Equal(stopped, want) {
				t.Errorf("stopped %v, want %v", stopped, want)
			}
			if warned := strings.Contains(output, "did not finish"); warned != tc.stops {
				t.Errorf("warned about the unfinished operation: %v, want %v\n%s", warned, tc.stops, output)
			}
			if started := stub.upCalls > 0; started != (tc.want == exitcode.ExitSuccess) {
				t.Errorf("compose up ran: %v with exit code %d", started, code)
			}
			after, err := registry.Read(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := after.Parties["alice"]; !ok {
				t.Errorf("parties = %v, want the earlier ones kept", after.Parties)
			}
		})
	}
}

func recordDockerCalls(t *testing.T) (calls func() string) {
	t.Helper()
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh not available")
	}
	bin := t.TempDir()
	callLog := filepath.Join(bin, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >>'" + callLog + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return func() string {
		b, err := os.ReadFile(callLog)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestStopProjectContainersKeepsVolumesAndImages(t *testing.T) {
	calls := recordDockerCalls(t)
	if err := stopProjectContainers(context.Background(), "canton-ms"); err != nil {
		t.Fatal(err)
	}
	if got := calls(); got != "compose -p canton-ms down --remove-orphans\n" {
		t.Errorf("docker calls = %q", got)
	}
}

func TestRunUp_RunningEntryWithoutComposeProjectIsRefused(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	const name = "no-project"
	seeded := registry.NewState(name, splice.LatestAlias)
	seeded.Status = registry.StatusRunning
	if err := registry.Write(seeded); err != nil {
		t.Fatalf("seed running instance: %v", err)
	}
	prev := listProjectContainers
	t.Cleanup(func() { listProjectContainers = prev })
	listProjectContainers = func(context.Context, string) ([]containers.Info, error) {
		t.Error("listed containers for an entry with no compose project")
		return nil, nil
	}

	stub := &composeRunnerStub{}
	if code, output := runUpWithStub(t, name, stub); code != exitcode.ExitUserError {
		t.Fatalf("RunUp = %d, want exitcode.ExitUserError\n%s", code, output)
	}
}

type doneRecorder struct {
	progress.NopProgress
	doneCalls int
}

func (d *doneRecorder) Done(string) { d.doneCalls++ }

func TestRunUp_EmitsDoneOnSuccess(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	projectDir := t.TempDir()
	envDir := filepath.Join(projectDir, "env")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatalf("mkdir env: %v", err)
	}
	for fname, body := range map[string]string{
		"sv-auth-on.env":           "AUTH_SV_VALIDATOR_USER_NAME=sv-user\nAUTH_SV_AUDIENCE=sv-aud\n",
		"app-provider-auth-on.env": "AUTH_APP_PROVIDER_VALIDATOR_USER_NAME=ap-user\nAUTH_APP_PROVIDER_AUDIENCE=ap-aud\n",
		"app-user-auth-on.env":     "AUTH_APP_USER_VALIDATOR_USER_NAME=au-user\nAUTH_APP_USER_AUDIENCE=au-aud\n",
	} {
		if err := os.WriteFile(filepath.Join(envDir, fname), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", fname, err)
		}
	}

	rec := &doneRecorder{}
	code := RunUp(context.Background(), rec, &UpOptions{
		Name:          "done-evt",
		Version:       splice.LatestAlias,
		SkipPreflight: true,
		FetchFn: func(_ context.Context, _ splice.Version, _ string, _ io.Writer) (string, error) {
			return projectDir, nil
		},
		NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
			return &composeRunnerStub{}
		},
	})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess", code)
	}
	if rec.doneCalls != 1 {
		t.Errorf("Progress.Done called %d times on success, want 1 (Web UI modal hangs without it)", rec.doneCalls)
	}
}

func TestRunUp_AlphaVersionWarns(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	projectDir := t.TempDir()
	envDir := filepath.Join(projectDir, "env")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatalf("mkdir env: %v", err)
	}
	for name, body := range map[string]string{
		"sv-auth-on.env":           "AUTH_SV_VALIDATOR_USER_NAME=sv-user\nAUTH_SV_AUDIENCE=sv-aud\n",
		"app-provider-auth-on.env": "AUTH_APP_PROVIDER_VALIDATOR_USER_NAME=ap-user\nAUTH_APP_PROVIDER_AUDIENCE=ap-aud\n",
		"app-user-auth-on.env":     "AUTH_APP_USER_VALIDATOR_USER_NAME=au-user\nAUTH_APP_USER_AUDIENCE=au-aud\n",
	} {
		if err := os.WriteFile(filepath.Join(envDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	var out, errBuf bytes.Buffer
	code := RunUp(context.Background(),
		&progress.TextProgress{OutW: &out, ErrW: &errBuf},
		&UpOptions{
			Name:          "alpha-warn",
			Version:       "token-standard-v2",
			SkipPreflight: true,
			FetchFn: func(_ context.Context, _ splice.Version, _ string, _ io.Writer) (string, error) {
				return projectDir, nil
			},
			NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
				return &composeRunnerStub{}
			},
		})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\nstdout=%q\nstderr=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(errBuf.String(), `selecting alpha-channel Splice "token-standard-v2"`) {
		t.Errorf("stderr missing alpha warning\nfull:\n%s", errBuf.String())
	}
}

func TestRunUp_UncuratedTagWithoutOptInRejected(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	var out, errBuf bytes.Buffer
	code := RunUp(context.Background(), &progress.TextProgress{OutW: &out, ErrW: &errBuf}, &UpOptions{
		Name:           "uncurated-default",
		Version:        "0.99.0-this-tag-does-not-exist",
		SkipPreflight:  true,
		AllowUncurated: false,
	})
	if code != exitcode.ExitUserError {
		t.Fatalf("RunUp code = %d, want ExitUserError; stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "--allow-uncurated") {
		t.Errorf("stderr should hint at --allow-uncurated, got %q", errBuf.String())
	}
}

type composeRunnerStub struct {
	upErr              error
	upCalls, waitCalls int
	firstCall          string
	excluded           []string
	bootstrapRecorder
}

func (s *composeRunnerStub) UpExcept(_ context.Context, excluded ...string) error {
	s.upCalls++
	s.excluded = excluded
	if s.firstCall == "" {
		s.firstCall = "UpExcept"
	}
	return s.upErr
}

func (s *composeRunnerStub) Up(context.Context) error {
	s.upCalls++
	if s.firstCall == "" {
		s.firstCall = "Up"
	}
	return s.upErr
}

func (s *composeRunnerStub) WaitForHealthy(context.Context) error {
	s.waitCalls++
	if s.firstCall == "" {
		s.firstCall = "WaitForHealthy"
	}
	return nil
}

func TestRunUp_CLIByteEquivalence(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	projectDir := t.TempDir()
	envDir := filepath.Join(projectDir, "env")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatalf("mkdir env: %v", err)
	}
	for name, body := range map[string]string{
		"sv-auth-on.env":           "AUTH_SV_VALIDATOR_USER_NAME=u\nAUTH_SV_AUDIENCE=a\n",
		"app-provider-auth-on.env": "AUTH_APP_PROVIDER_VALIDATOR_USER_NAME=u\nAUTH_APP_PROVIDER_AUDIENCE=a\n",
		"app-user-auth-on.env":     "AUTH_APP_USER_VALIDATOR_USER_NAME=u\nAUTH_APP_USER_AUDIENCE=a\n",
	} {
		if err := os.WriteFile(filepath.Join(envDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	var out, errBuf bytes.Buffer
	code := RunUp(context.Background(),
		&progress.TextProgress{OutW: &out, ErrW: &errBuf},
		&UpOptions{
			Name:          "cli-bytes",
			Version:       splice.LatestAlias,
			SkipPreflight: true,
			FetchFn: func(_ context.Context, _ splice.Version, _ string, _ io.Writer) (string, error) {
				return projectDir, nil
			},
			NewRunner: func(string, []string, []string, []string, string, io.Writer) composeOps {
				return &composeRunnerStub{}
			},
		})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d; stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}

	stdout := out.String()

	mustContain := []string{
		"Starting Canton LocalNet",
		"Starting services...",
		"Waiting for services to become healthy...",
		"is ready",
	}
	for _, want := range mustContain {
		if !strings.Contains(stdout, want) {
			t.Errorf("CLI stdout missing %q\nfull:\n%s", want, stdout)
		}
	}

	mustNotContain := []string{
		"Resolving version + adapter",
		"Acquiring instance lock",
		"Fetching Splice LocalNet",
		"Persisting state + writing overlay",
		"Capturing JWTs · registering endpoints",
	}
	for _, banned := range mustNotContain {
		if strings.Contains(stdout, banned) {
			t.Errorf("silent step leaked into CLI stdout: %q\nfull:\n%s",
				banned, stdout)
		}
	}
}

func TestRunUp_LockReleasedAfterDownIsReusable(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	name := "reuse-test"

	release, err := registry.Lock(name)
	if err != nil {
		t.Fatalf("first Lock: %v", err)
	}
	release()

	release2, err := registry.Lock(name)
	if err != nil {
		t.Fatalf("second Lock after release: %v", err)
	}
	release2()
}

func TestCaptureCredentials_SignsEveryParticipant(t *testing.T) {
	s := registry.NewState("cap", "0.10.4")
	s.ProjectDir = fakeSpliceProject(t)
	s.Topology = registry.BuiltinTopology("0.10.4", nil, nil, nil)
	s.Topology.Participants = append(s.Topology.Participants, registry.Participant{
		Name: "alpha",
		Auth: registry.ParticipantAuth{User: "alpha-ledger-api-user", Audience: "https://canton.network.global"},
	})

	var errw bytes.Buffer
	got := captureCredentials(s, &errw)

	if len(got) != 4 {
		t.Fatalf("captured %d credentials, want 4: %v", len(got), got)
	}
	if c := got["app-user"]; c.User != "au-user" || c.Audience != "au-aud" || c.JWT == "" {
		t.Errorf("app-user = %+v", c)
	}
	if c := got["alpha"]; c.Role != "alpha" || c.User != "alpha-ledger-api-user" || c.JWT == "" {
		t.Errorf("alpha = %+v", c)
	}
	if strings.Count(errw.String(), "unsafe") != 1 {
		t.Errorf("stderr = %q, want the dev-secret warning once", errw.String())
	}
}

func TestCaptureCredentials_MissingEnvFileCapturesNothing(t *testing.T) {
	s := registry.NewState("cap", "0.10.4")
	s.ProjectDir = t.TempDir()
	s.Topology = registry.BuiltinTopology("0.10.4", nil, nil, nil)

	var errw bytes.Buffer
	if got := captureCredentials(s, &errw); got != nil {
		t.Errorf("captureCredentials = %v, want nil", got)
	}
	if !strings.Contains(errw.String(), "could not read auth env files") {
		t.Errorf("stderr = %q", errw.String())
	}
}
