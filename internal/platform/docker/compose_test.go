package docker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

type recorder struct {
	calls []*exec.Cmd
}

func (r *recorder) factory(ctx context.Context, name string, arg ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "true")
	cmd.Args = append([]string{name}, arg...)
	r.calls = append(r.calls, cmd)
	return cmd
}

type scriptedRecorder struct {
	calls  []*exec.Cmd
	argvs  [][]string
	script func(args []string) (stdout string, exitCode int)
}

func (r *scriptedRecorder) factory(ctx context.Context, name string, arg ...string) *exec.Cmd {
	argv := append([]string{name}, arg...)
	stdout, exit := r.script(argv)
	shellScript := "printf %s " + shellQuote(stdout) + "; exit " + strconv.Itoa(exit)
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", shellScript)
	r.calls = append(r.calls, cmd)
	r.argvs = append(r.argvs, argv)
	return cmd
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func runnerForWiring(t *testing.T, rec *recorder) *ComposeRunner {
	t.Helper()
	return &ComposeRunner{
		ProjectName:  "canton-test",
		ComposeFiles: []string{"compose.yaml", "overlay.yaml"},
		EnvFiles:     []string{"compose.env", "env/common.env"},
		Env:          []string{"PARTY_HINT=test-localparty-1", "DOCKER_NETWORK=test"},
		WorkDir:      t.TempDir(),
		commandFn:    rec.factory,
	}
}

func argvOf(cmd *exec.Cmd) []string { return cmd.Args }

func assertArgvContains(t *testing.T, got []string, want []string, label string) {
	t.Helper()
	g := strings.Join(got, " ")
	for _, w := range want {
		if !strings.Contains(g, w) {
			t.Errorf("%s argv missing %q\nfull argv: %v", label, w, got)
		}
	}
}

func TestUpArgvIncludesProjectFilesAndEnvFiles(t *testing.T) {
	rec := &recorder{}
	c := runnerForWiring(t, rec)
	_ = c.Up(context.Background())

	if len(rec.calls) == 0 {
		t.Fatal("no command ran")
	}
	argv := argvOf(rec.calls[len(rec.calls)-1])
	assertArgvContains(t, argv, []string{
		"docker", "compose",
		"-p", "canton-test",
		"-f", "compose.yaml",
		"-f", "overlay.yaml",
		"--env-file", "compose.env",
		"--env-file", "env/common.env",
		"up", "-d",
	}, "Up")

	if i, j := indexOf(argv, "compose.yaml"), indexOf(argv, "overlay.yaml"); i > j {
		t.Errorf("compose files out of order: %v", argv)
	}
}

func TestEveryMethodPropagatesWorkDirAndEnv(t *testing.T) {
	cases := []struct {
		name string
		run  func(c *ComposeRunner)
	}{
		{"Up", func(c *ComposeRunner) { _ = c.Up(context.Background()) }},
		{"Down", func(c *ComposeRunner) { _ = c.Down(context.Background()) }},
		{"Restart", func(c *ComposeRunner) { _ = c.Restart(context.Background()) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			c := runnerForWiring(t, rec)
			tc.run(c)

			if len(rec.calls) == 0 {
				t.Fatalf("%s ran no command", tc.name)
			}
			for _, cmd := range rec.calls {
				if cmd.Dir != c.WorkDir {
					t.Errorf("%s did not set cmd.Dir to runner WorkDir: got %q want %q",
						tc.name, cmd.Dir, c.WorkDir)
				}
				if !reflect.DeepEqual(cmd.Env, []string{
					"PARTY_HINT=test-localparty-1", "DOCKER_NETWORK=test",
				}) {
					t.Errorf("%s did not set cmd.Env: got %v", tc.name, cmd.Env)
				}
			}
		})
	}
}

func TestDownArgvShape(t *testing.T) {
	rec := &recorder{}
	c := runnerForWiring(t, rec)
	_ = c.Down(context.Background())

	if len(rec.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(rec.calls))
	}
	assertArgvContains(t, argvOf(rec.calls[0]), []string{
		"docker", "compose",
		"-p", "canton-test",
		"down", "--volumes", "--remove-orphans", "--rmi local",
	}, "Down")
}

func TestTeardownRemovesBuiltImagesOnlyOnRemove(t *testing.T) {
	cases := []struct {
		name string
		run  func(*ComposeRunner) error
		want []string
	}{
		{
			name: "down keeps volumes and images",
			run:  func(c *ComposeRunner) error { return c.Stop(context.Background(), false) },
			want: []string{"docker", "compose", "-p", "canton-test", "down", "--remove-orphans"},
		},
		{
			name: "remove deletes volumes and built images",
			run:  func(c *ComposeRunner) error { return c.Stop(context.Background(), true) },
			want: []string{"docker", "compose", "-p", "canton-test", "down", "--remove-orphans", "--volumes", "--rmi", "local"},
		},
		{
			name: "force down keeps volumes and images",
			run:  func(c *ComposeRunner) error { return c.ForceStop(context.Background(), false) },
			want: []string{"docker", "compose", "-p", "canton-test", "down", "--remove-orphans", "--timeout", "10"},
		},
		{
			name: "force remove deletes volumes and built images",
			run:  func(c *ComposeRunner) error { return c.ForceStop(context.Background(), true) },
			want: []string{"docker", "compose", "-p", "canton-test", "down", "--remove-orphans", "--timeout", "10", "--volumes", "--rmi", "local"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			if err := tc.run(runnerForWiring(t, rec)); err != nil {
				t.Fatalf("teardown: %v", err)
			}
			if len(rec.calls) != 1 {
				t.Fatalf("expected 1 call, got %d", len(rec.calls))
			}
			if got := argvOf(rec.calls[0]); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("argv mismatch\n got: %v\nwant: %v", got, tc.want)
			}
		})
	}
}

// Why this is load-bearing: every Splice LocalNet service is
// profile-gated. When `-f` is present, `docker compose down` applies
// profile filtering and removes only non-profiled / enabled-profile
// services — for Splice that's the empty set, so down silently no-ops
// (exit 0) and leaves every container running. The `-p`-only form reads
// the running project from the engine by label and is profile-agnostic.
// Re-adding `-f` here would resurrect that data-stranding bug. See
// CONTRIBUTING.md "Docker Compose teardown must be `-p`-only".
func TestStopTeardownIsProjectLabelOnly(t *testing.T) {
	for _, removeVolumes := range []bool{false, true} {
		rec := &recorder{}
		c := runnerForWiring(t, rec)
		_ = c.Stop(context.Background(), removeVolumes)

		if len(rec.calls) != 1 {
			t.Fatalf("removeVolumes=%v: expected 1 call, got %d", removeVolumes, len(rec.calls))
		}
		argv := argvOf(rec.calls[0])

		for _, banned := range []string{"-f", "--env-file", "--profile"} {
			if contains(argv, banned) {
				t.Errorf("removeVolumes=%v: Stop argv must not contain %q (profile filtering would strand containers)\nfull argv: %v",
					removeVolumes, banned, argv)
			}
		}
		assertArgvContains(t, argv, []string{
			"docker", "compose", "-p", "canton-test", "down", "--remove-orphans",
		}, "Stop")
		if removeVolumes && !contains(argv, "--volumes") {
			t.Errorf("Stop(removeVolumes=true) argv missing --volumes\nfull argv: %v", argv)
		}
		if !removeVolumes && contains(argv, "--volumes") {
			t.Errorf("Stop(removeVolumes=false) argv must not contain --volumes\nfull argv: %v", argv)
		}
	}
}

// Same rationale as TestStopTeardownIsProjectLabelOnly: Splice services
// are profile-gated, so a `-f`-driven `compose stop`/`start` would apply
// profile filtering and no-op on the whole (empty) profile set. See
// CONTRIBUTING.md "Docker Compose teardown must be `-p`-only".
func TestStopContainersAndStartAreProjectLabelOnly(t *testing.T) {
	cases := []struct {
		name string
		run  func(c *ComposeRunner)
		verb string
	}{
		{"StopContainers", func(c *ComposeRunner) { _ = c.StopContainers(context.Background()) }, "stop"},
		{"Start", func(c *ComposeRunner) { _ = c.Start(context.Background()) }, "start"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			c := runnerForWiring(t, rec)
			tc.run(c)

			if len(rec.calls) != 1 {
				t.Fatalf("%s: expected 1 call, got %d", tc.name, len(rec.calls))
			}
			argv := argvOf(rec.calls[0])
			for _, banned := range []string{"-f", "--env-file", "--profile"} {
				if contains(argv, banned) {
					t.Errorf("%s argv must not contain %q (profile filtering would no-op)\nfull argv: %v",
						tc.name, banned, argv)
				}
			}
			assertArgvContains(t, argv, []string{
				"docker", "compose", "-p", "canton-test", tc.verb,
			}, tc.name)
		})
	}
}

func TestWorkDirOrFallback(t *testing.T) {
	existing := t.TempDir()
	if got := workDirOrFallback(existing); got != existing {
		t.Errorf("existing dir: got %q, want %q", got, existing)
	}
	missing := filepath.Join(t.TempDir(), "pruned-cache")
	if got := workDirOrFallback(missing); got != os.TempDir() {
		t.Errorf("missing dir: got %q, want TempDir %q", got, os.TempDir())
	}
	if got := workDirOrFallback(""); got != os.TempDir() {
		t.Errorf("empty dir: got %q, want TempDir %q", got, os.TempDir())
	}
}

func TestRemainingContainers_FiltersByProjectAndParsesIDs(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh for scripted docker fake")
	}
	rec := &scriptedRecorder{script: func(args []string) (string, int) {
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "ps") ||
			!strings.Contains(joined, "label=com.docker.compose.project=canton-test") {
			t.Errorf("argv = %v; want `docker ps` with the project-label filter", args)
		}
		return "abc123\ndef456\n", 0
	}}
	c := &ComposeRunner{ProjectName: "canton-test", WorkDir: t.TempDir(), commandFn: rec.factory}
	ids, err := c.RemainingContainers(context.Background())
	if err != nil {
		t.Fatalf("RemainingContainers: %v", err)
	}
	if len(ids) != 2 || ids[0] != "abc123" || ids[1] != "def456" {
		t.Errorf("ids = %v, want [abc123 def456]", ids)
	}
}

func contains(argv []string, want string) bool {
	for _, a := range argv {
		if a == want {
			return true
		}
	}
	return false
}

func TestRestartArgvShape(t *testing.T) {
	rec := &recorder{}
	c := runnerForWiring(t, rec)
	_ = c.Restart(context.Background())

	if len(rec.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(rec.calls))
	}
	assertArgvContains(t, argvOf(rec.calls[0]), []string{
		"docker", "compose",
		"-p", "canton-test",
		"-f", "compose.yaml",
		"-f", "overlay.yaml",
		"--env-file", "compose.env",
		"--env-file", "env/common.env",
		"restart",
	}, "Restart")
}

func TestRestartArgvWithServices(t *testing.T) {
	rec := &recorder{}
	c := runnerForWiring(t, rec)
	_ = c.Restart(context.Background(), "canton", "splice")

	if len(rec.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(rec.calls))
	}
	argv := argvOf(rec.calls[0])
	assertArgvContains(t, argv, []string{"restart", "canton", "splice"}, "Restart(services)")

	ri := indexOf(argv, "restart")
	if ri < 0 || ri+2 >= len(argv) {
		t.Fatalf("restart not found or not enough trailing args: %v", argv)
	}
	if argv[ri+1] != "canton" || argv[ri+2] != "splice" {
		t.Errorf("service args out of order: got %v after 'restart'", argv[ri+1:])
	}
}

func TestClassifyHealth(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantReady bool
		wantFatal string
	}{
		{
			name:      "all_healthy",
			raw:       "canton\trunning\thealthy\nsplice\trunning\thealthy\nnginx\trunning\thealthy\n",
			wantReady: true,
		},
		{
			name:      "running_without_healthcheck_counts_as_ready",
			raw:       "canton\trunning\thealthy\npostgres\trunning\t\n",
			wantReady: true,
		},
		{
			name:      "all_running_no_healthcheck",
			raw:       "a\trunning\t\nb\trunning\t\n",
			wantReady: true,
		},
		{
			name:      "starting_keeps_polling",
			raw:       "canton\trunning\thealthy\nsplice\trunning\tstarting\n",
			wantReady: false,
		},
		{
			// Splice's containers report unhealthy mid-onboarding;
			// the WaitForHealthy timeout is the actual gate.
			// classifyHealth should keep polling, not fail fast.
			name:      "unhealthy_keeps_polling",
			raw:       "canton\trunning\thealthy\nsplice\trunning\tunhealthy\n",
			wantReady: false,
		},
		{
			name:      "unhealthy_recovers_to_healthy",
			raw:       "canton\trunning\thealthy\nsplice\trunning\thealthy\n",
			wantReady: true,
		},
		{
			name:      "exited_is_fatal",
			raw:       "canton\trunning\thealthy\npostgres\texited\t\n",
			wantFatal: `service "postgres" is in state "exited"`,
		},
		{
			name:      "dead_is_fatal",
			raw:       "canton\tdead\t\n",
			wantFatal: `service "canton" is in state "dead"`,
		},
		{
			name:      "no_services_yet",
			raw:       "",
			wantReady: false,
		},
		{
			name:      "blank_lines_ignored",
			raw:       "\n\ncanton\trunning\thealthy\n\n",
			wantReady: true,
		},
		{
			name:      "created_state_keeps_polling",
			raw:       "canton\tcreated\t\n",
			wantReady: false,
		},
		{
			name:      "restarting_keeps_polling",
			raw:       "canton\trestarting\t\n",
			wantReady: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ready, fatal := classifyHealth([]byte(tt.raw), nil)
			if tt.wantFatal != "" {
				if fatal == nil {
					t.Fatalf("expected fatal error containing %q, got nil; ready=%v", tt.wantFatal, ready)
				}
				if !strings.Contains(fatal.Error(), tt.wantFatal) {
					t.Errorf("fatal error mismatch:\n  got:  %v\n  want: %s", fatal, tt.wantFatal)
				}
				return
			}
			if fatal != nil {
				t.Fatalf("unexpected fatal: %v", fatal)
			}
			if ready != tt.wantReady {
				t.Errorf("ready: got %v, want %v", ready, tt.wantReady)
			}
		})
	}
}

func skipIfNoShell(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh not available; behaviour tests skipped on this platform")
	}
}

func TestWaitForHealthyReturnsOnFatal(t *testing.T) {
	skipIfNoShell(t)
	// Use a genuinely fatal state — exited — since unhealthy is not
	// fatal (Splice flips unhealthy briefly during onboarding; the
	// WaitForHealthy timeout is the real gate for that).
	rec := &scriptedRecorder{
		script: func(args []string) (string, int) {
			return "canton\trunning\thealthy\npostgres\texited\t\n", 0
		},
	}
	c := &ComposeRunner{
		ProjectName: "p", WorkDir: ".",
		commandFn: rec.factory,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.WaitForHealthy(ctx)
	if err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("expected exited fatal, got %v", err)
	}
}

// TestWaitForHealthyRecoversFromTransientUnhealthy proves the
// behaviour: an unhealthy snapshot must not terminate the poller.
// Splice routinely reports unhealthy during
// onboarding, then settles to healthy. We script two ps calls in
// sequence: the first returns unhealthy, the second healthy. The
// poller must keep going past the first and succeed on the second.
func TestWaitForHealthyRecoversFromTransientUnhealthy(t *testing.T) {
	skipIfNoShell(t)
	calls := 0
	rec := &scriptedRecorder{
		script: func(args []string) (string, int) {
			calls++
			if calls == 1 {
				return "canton\trunning\thealthy\nsplice\trunning\tunhealthy\n", 0
			}
			return "canton\trunning\thealthy\nsplice\trunning\thealthy\n", 0
		},
	}
	c := &ComposeRunner{
		ProjectName: "p", WorkDir: ".",
		commandFn: rec.factory,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.WaitForHealthy(ctx); err != nil {
		t.Fatalf("expected success after transient unhealthy, got %v", err)
	}
	if calls < 2 {
		t.Errorf("expected at least 2 polls (unhealthy → healthy), got %d", calls)
	}
}

func TestWaitForHealthySucceedsWhenAllHealthy(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{
		script: func(args []string) (string, int) {
			return "canton\trunning\thealthy\nsplice\trunning\thealthy\n", 0
		},
	}
	c := &ComposeRunner{
		ProjectName: "p", WorkDir: ".",
		commandFn: rec.factory,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForHealthy(ctx); err != nil {
		t.Fatalf("WaitForHealthy: %v", err)
	}
}

func TestWaitForHealthyTimesOut(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{
		script: func(args []string) (string, int) {
			return "canton\trunning\tstarting\n", 0
		},
	}
	c := &ComposeRunner{
		ProjectName: "p", WorkDir: ".",
		commandFn: rec.factory,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := c.WaitForHealthy(ctx)
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !strings.Contains(err.Error(), "timed out") && !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestDiscoverPortParsesIPv4AndIPv6(t *testing.T) {
	skipIfNoShell(t)
	cases := []struct {
		name   string
		stdout string
		want   int
	}{
		{"ipv4", "0.0.0.0:54321\n", 54321},
		{"ipv6", "[::]:54322\n", 54322},
		{"empty", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &scriptedRecorder{
				script: func(args []string) (string, int) { return tc.stdout, 0 },
			}
			c := &ComposeRunner{
				ProjectName: "p", WorkDir: ".",
				commandFn: rec.factory,
			}
			got, err := c.DiscoverPort(context.Background(), "canton", 4001)
			if err != nil {
				t.Fatalf("DiscoverPort: %v", err)
			}
			if got != tc.want {
				t.Errorf("got port %d, want %d", got, tc.want)
			}
		})
	}
}

func TestEndpointsParsesNamePublishersPairs(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{
		script: func(args []string) (string, int) {
			return "canton\t0.0.0.0:54321->4001/tcp\n" +
				"nginx\t0.0.0.0:60001->2000/tcp, 0.0.0.0:60002->3000/tcp\n", 0
		},
	}
	c := &ComposeRunner{
		ProjectName: "p", WorkDir: ".",
		commandFn: rec.factory,
	}
	got := c.Endpoints(context.Background())
	want := map[string]string{
		"canton": "0.0.0.0:54321->4001/tcp",
		"nginx":  "0.0.0.0:60001->2000/tcp, 0.0.0.0:60002->3000/tcp",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Endpoints mismatch:\n  got:  %v\n  want: %v", sortKeys(got), sortKeys(want))
	}
}

func TestPsUsesComposeRunnerCommandSeam(t *testing.T) {
	skipIfNoShell(t)
	wantOut := "demo-canton\trunning\thealthy\tsplice/canton:0.6.4\t4400->4400/tcp\n"
	rec := &scriptedRecorder{
		script: func(args []string) (string, int) {
			return wantOut, 0
		},
	}
	c := &ComposeRunner{
		ProjectName: "canton-demo",
		WorkDir:     t.TempDir(),
		Env:         []string{"DOCKER_HOST=unix:///tmp/docker.sock"},
		commandFn:   rec.factory,
	}
	out, err := c.Ps(context.Background())
	if err != nil {
		t.Fatalf("Ps: %v", err)
	}
	if string(out) != wantOut {
		t.Errorf("Ps output = %q, want %q", string(out), wantOut)
	}
	if len(rec.argvs) != 1 {
		t.Fatalf("expected 1 docker call, got %d", len(rec.argvs))
	}
	wantArgv := []string{
		"docker", "compose", "-p", "canton-demo", "ps", "--all",
		"--format", "{{.Name}}\t{{.State}}\t{{.Health}}\t{{.Image}}\t{{json .Publishers}}\t{{.Service}}\t{{.ExitCode}}",
	}
	if !reflect.DeepEqual(rec.argvs[0], wantArgv) {
		t.Errorf("argv mismatch:\n  got:  %v\n  want: %v", rec.argvs[0], wantArgv)
	}
	if rec.calls[0].Dir != c.WorkDir {
		t.Errorf("cmd.Dir = %q, want %q", rec.calls[0].Dir, c.WorkDir)
	}
	if !reflect.DeepEqual(rec.calls[0].Env, []string{"DOCKER_HOST=unix:///tmp/docker.sock"}) {
		t.Errorf("cmd.Env = %v", rec.calls[0].Env)
	}
}

func TestScriptedCommandsAlsoPropagateDirAndEnv(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{
		script: func(args []string) (string, int) { return "", 0 },
	}
	c := &ComposeRunner{
		ProjectName: "p",
		WorkDir:     "/tmp/splice-cache",
		Env:         []string{"PARTY_HINT=x"},
		commandFn:   rec.factory,
	}
	_, _ = c.healthSnapshot(context.Background())
	_ = c.Endpoints(context.Background())
	_, _ = c.DiscoverPort(context.Background(), "svc", 1234)
	if len(rec.calls) != 3 {
		t.Fatalf("expected 3 calls, got %d", len(rec.calls))
	}
	for i, cmd := range rec.calls {
		if cmd.Dir != "/tmp/splice-cache" {
			t.Errorf("call %d: cmd.Dir = %q, want /tmp/splice-cache", i, cmd.Dir)
		}
		if !reflect.DeepEqual(cmd.Env, []string{"PARTY_HINT=x"}) {
			t.Errorf("call %d: cmd.Env = %v, want [PARTY_HINT=x]", i, cmd.Env)
		}
	}
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

// TestAllBlockersAreSpliceStarting locks in the narrow gate for the
// out-of-band readyz fallback: it fires ONLY when every non-ready
// service is a `*-splice`-named container in running/starting state.
// The V2 alpha's `-dev` splice image ships a broken in-container
// HEALTHCHECK probe so docker stays at `starting` forever; the
// fallback lets WaitForHealthy probe `/api/validator/readyz` from
// outside and proceed when the validator actually responds.
func TestAllBlockersAreSpliceStarting(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "all_healthy_no_blockers",
			raw:  "v2-canton\trunning\thealthy\nv2-splice\trunning\thealthy\n",
			want: false,
		},
		{
			name: "only_splice_starting_fires",
			raw:  "v2-canton\trunning\thealthy\nv2-postgres\trunning\thealthy\nv2-splice\trunning\tstarting\n",
			want: true,
		},
		{
			name: "splice_starting_plus_other_starting_does_not_fire",
			raw:  "v2-canton\trunning\thealthy\nv2-nginx\trunning\tstarting\nv2-splice\trunning\tstarting\n",
			want: false,
		},
		{
			name: "splice_unhealthy_does_not_fire",
			raw:  "v2-canton\trunning\thealthy\nv2-splice\trunning\tunhealthy\n",
			want: false,
		},
		{
			name: "non_splice_starting_does_not_fire",
			raw:  "v2-canton\trunning\tstarting\nv2-splice\trunning\thealthy\n",
			want: false,
		},
		{
			name: "empty_input_does_not_fire",
			raw:  "",
			want: false,
		},
	}
	c := &ComposeRunner{}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := c.allBlockersAreSpliceStarting([]byte(tc.raw))
			if got != tc.want {
				t.Fatalf("got %v, want %v\nraw=%q", got, tc.want, tc.raw)
			}
		})
	}
}

func TestSpliceContainerName(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "finds_first_splice", raw: "v2-canton\trunning\thealthy\nv2-splice\trunning\tstarting\n", want: "v2-splice"},
		{name: "different_project_prefix", raw: "obs-canton\trunning\thealthy\nobs-splice\trunning\tstarting\n", want: "obs-splice"},
		{name: "no_splice_returns_empty", raw: "canton\trunning\thealthy\n", want: ""},
		{name: "empty_input_returns_empty", raw: "", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := spliceContainerName([]byte(tc.raw))
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

const spliceStartingSnapshot = "gate-canton\trunning\thealthy\tcanton\t0\n" +
	"gate-postgres\trunning\thealthy\tpostgres\t0\n" +
	"gate-splice\trunning\tstarting\tsplice\t0\n"

func spliceProbeRecorder(healthCheckExit, readyzExit int) *scriptedRecorder {
	return configuredProbeRecorder(`["CMD","bash","/app/health-check.sh"]`, map[string]int{"bash /app/health-check.sh": healthCheckExit}, readyzExit)
}

func configuredProbeRecorder(healthCheck string, checkExits map[string]int, readyzExit int) *scriptedRecorder {
	return &scriptedRecorder{script: func(argv []string) (string, int) {
		if len(argv) > 3 && slices.Equal(argv[:3], []string{"docker", "exec", "gate-splice"}) {
			if exit, ok := checkExits[strings.Join(argv[3:], " ")]; ok {
				return "", exit
			}
		}
		switch {
		case slices.Equal(argv, []string{"docker", "container", "inspect", "--format", "{{json .Config.Healthcheck.Test}}", "gate-splice"}):
			if healthCheck == "" {
				return "", 1
			}
			return healthCheck, 0
		case len(argv) > 4 && slices.Equal(argv[:4], []string{"docker", "exec", "gate-splice", "curl"}):
			return "", readyzExit
		case slices.Contains(argv, "ps"):
			return spliceStartingSnapshot, 0
		}
		return "", 1
	}}
}

func execCalls(rec *scriptedRecorder) [][]string {
	var out [][]string
	for _, argv := range rec.argvs {
		if len(argv) > 1 && argv[1] == "exec" {
			out = append(out, argv)
		}
	}
	return out
}

func TestWaitForHealthyEndsWhenTheSpliceHealthCheckPasses(t *testing.T) {
	skipIfNoShell(t)
	rec := spliceProbeRecorder(0, 127)
	c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForHealthy(ctx); err != nil {
		t.Fatalf("WaitForHealthy: %v", err)
	}
	want := [][]string{{"docker", "exec", "gate-splice", "bash", "/app/health-check.sh"}}
	if got := execCalls(rec); !reflect.DeepEqual(got, want) {
		t.Fatalf("exec calls = %v, want %v", got, want)
	}
}

func TestWaitForHealthyKeepsWaitingWhileTheSpliceHealthCheckFails(t *testing.T) {
	skipIfNoShell(t)
	rec := spliceProbeRecorder(1, 127)
	c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err := c.WaitForHealthy(ctx)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("WaitForHealthy = %v, want a timeout", err)
	}
	if len(execCalls(rec)) == 0 {
		t.Fatal("the splice probe never ran")
	}
}

func TestWaitForHealthyFallsBackToValidatorReadyz(t *testing.T) {
	skipIfNoShell(t)
	rec := spliceProbeRecorder(1, 0)
	c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForHealthy(ctx); err != nil {
		t.Fatalf("WaitForHealthy: %v", err)
	}
	want := [][]string{
		{"docker", "exec", "gate-splice", "bash", "/app/health-check.sh"},
		{"docker", "exec", "gate-splice", "curl", "-sf", "-o", "/dev/null", "http://localhost:2903/api/validator/readyz"},
	}
	if got := execCalls(rec); !reflect.DeepEqual(got, want) {
		t.Fatalf("exec calls = %v, want %v", got, want)
	}
}

const generatedValidatorsCheck = `["CMD","bash","/app/devkit/health-check.sh"]`

func TestWaitForHealthyRunsTheHealthCheckOfTheContainer(t *testing.T) {
	skipIfNoShell(t)
	runners := map[string]ComposeRunner{
		"up and restart": {ProjectName: "p", WorkDir: ".", ComposeFiles: []string{"compose.yaml", "compose.localnet.yaml"}, Profiles: []string{"sv", "app-provider"}},
		"start":          {ProjectName: "p", WorkDir: "."},
	}
	for what, runner := range runners {
		for _, tc := range []struct {
			name        string
			healthCheck string
			exits       map[string]int
			readyzExit  int
			healthy     bool
		}{
			{"a generated validator is still starting", generatedValidatorsCheck, map[string]int{"bash /app/devkit/health-check.sh": 1, "bash /app/health-check.sh": 0}, 0, false},
			{"a generated validator is still starting without app-user", generatedValidatorsCheck, map[string]int{"bash /app/devkit/health-check.sh": 1, "bash /app/health-check.sh": 0}, 7, false},
			{"every validator is up without app-user", generatedValidatorsCheck, map[string]int{"bash /app/devkit/health-check.sh": 0, "bash /app/health-check.sh": 0}, 7, true},
			{"a shell health check", `["CMD-SHELL","wget -q localhost:9103"]`, map[string]int{"/bin/sh -c wget -q localhost:9103": 0}, 7, true},
			{"the container cannot be inspected", "", map[string]int{"bash /app/health-check.sh": 0}, 0, false},
			{"no health check", `["NONE"]`, map[string]int{"bash /app/health-check.sh": 0}, 0, false},
		} {
			t.Run(what+"/"+tc.name, func(t *testing.T) {
				rec := configuredProbeRecorder(tc.healthCheck, tc.exits, tc.readyzExit)
				c := runner
				c.commandFn = rec.factory
				timeout := 5 * time.Second
				if !tc.healthy {
					timeout = 300 * time.Millisecond
				}
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				if err := c.WaitForHealthy(ctx); (err == nil) != tc.healthy {
					t.Fatalf("WaitForHealthy = %v, want healthy %v; exec calls %v", err, tc.healthy, execCalls(rec))
				}
			})
		}
	}
}

func TestWaitForHealthyDoesNotProbeSpliceWhileAnotherServiceStarts(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func(argv []string) (string, int) {
		if slices.Contains(argv, "ps") {
			return "gate-canton\trunning\tstarting\tcanton\t0\n" + "gate-splice\trunning\tstarting\tsplice\t0\n", 0
		}
		return "", 0
	}}
	c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := c.WaitForHealthy(ctx); err == nil {
		t.Fatal("WaitForHealthy returned while canton was still starting")
	}
	if got := execCalls(rec); len(got) != 0 {
		t.Fatalf("probed splice while canton was starting: %v", got)
	}
}

func sortKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k, v := range m {
		ks = append(ks, k+"="+v)
	}
	sort.Strings(ks)
	return ks
}
