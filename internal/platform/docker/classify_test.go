package docker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClassifyContainer(t *testing.T) {
	cases := []struct {
		state, health string
		exitCode      int
		oneShot       bool
		want          Verdict
	}{
		{"running", "healthy", 0, false, VerdictReady},
		{"running", "", 0, false, VerdictReady},
		{"running", "starting", 0, false, VerdictWaiting},
		{"running", "unhealthy", 0, false, VerdictWaiting},
		{"running", "", 0, true, VerdictReady},
		{"created", "", 0, true, VerdictWaiting},
		{"restarting", "", 0, false, VerdictWaiting},
		{"exited", "", 0, true, VerdictCompleted},
		{"exited", "", 1, true, VerdictFailed},
		{"exited", "", 0, false, VerdictFailed},
		{"exited", "", 137, false, VerdictFailed},
		{"dead", "", 0, true, VerdictFailed},
		{"paused", "", 0, false, VerdictFailed},
		{"removing", "", 0, false, VerdictFailed},
	}
	for _, c := range cases {
		got := ClassifyContainer(c.state, c.health, c.exitCode, c.oneShot)
		if got != c.want {
			t.Errorf("ClassifyContainer(%q, %q, %d, oneShot=%v) = %s, want %s",
				c.state, c.health, c.exitCode, c.oneShot, got, c.want)
		}
	}
}

func TestVerdictHealthy(t *testing.T) {
	for v, want := range map[Verdict]bool{
		VerdictReady: true, VerdictCompleted: true, VerdictWaiting: false, VerdictFailed: false,
	} {
		if v.Healthy() != want {
			t.Errorf("%s.Healthy() = %v, want %v", v, v.Healthy(), want)
		}
	}
}

func TestParsePsRow(t *testing.T) {
	row, ok := parsePsRow("demo-multi-sync-startup\texited\t\tmulti-sync-startup\t0\r")
	if !ok || row.Name != "demo-multi-sync-startup" || row.State != "exited" ||
		row.Service != "multi-sync-startup" || row.ExitCode != 0 {
		t.Errorf("five-column row parsed as %+v (ok=%v)", row, ok)
	}
	row, ok = parsePsRow("demo-splice\trunning\thealthy")
	if !ok || row.Service != "" || row.Health != "healthy" {
		t.Errorf("three-column row parsed as %+v (ok=%v)", row, ok)
	}
	row, _ = parsePsRow("demo-x\texited\t\tx\t137")
	if row.ExitCode != 137 {
		t.Errorf("exit code = %d, want 137", row.ExitCode)
	}
	if _, ok := parsePsRow("demo-splice\trunning"); ok {
		t.Error("two-column row must not parse")
	}
}

const spliceMultiSyncConfig = `{
  "name": "canton-demo",
  "services": {
    "canton": {"depends_on": {"postgres": {"condition": "service_healthy", "required": true}}},
    "multi-sync-ready": {"depends_on": {"multi-sync-startup": {"condition": "service_completed_successfully", "required": true}}},
    "multi-sync-startup": {"depends_on": {"splice": {"condition": "service_healthy", "required": true}}},
    "nginx": {"depends_on": {"splice": {"condition": "service_healthy", "required": true}}},
    "postgres": {},
    "splice": {"depends_on": {"canton": {"condition": "service_healthy", "required": true}}}
  }
}`

func TestOneShotServicesFromConfig(t *testing.T) {
	got, err := oneShotServicesFromConfig([]byte(spliceMultiSyncConfig))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "multi-sync-startup" {
		t.Errorf("one-shot services = %v, want [multi-sync-startup]", got)
	}
	none, err := oneShotServicesFromConfig([]byte(`{"services":{"canton":{},"splice":{"depends_on":{"canton":{"condition":"service_healthy"}}}}}`))
	if err != nil || len(none) != 0 {
		t.Errorf("default profile one-shots = %v, %v; want none", none, err)
	}
	if _, err := oneShotServicesFromConfig([]byte("not json")); err == nil {
		t.Error("invalid config JSON must error")
	}
}

func TestDetectOneShotServicesRunsComposeConfig(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func([]string) (string, int) { return spliceMultiSyncConfig, 0 }}
	c := &ComposeRunner{ProjectName: "canton-demo", WorkDir: ".", Profiles: []string{"multi-sync"}, commandFn: rec.factory}
	got, err := c.DetectOneShotServices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "multi-sync-startup" {
		t.Errorf("DetectOneShotServices = %v", got)
	}
	argv := strings.Join(rec.argvs[0], " ")
	if !strings.Contains(argv, "--profile multi-sync") || !strings.HasSuffix(argv, "config --format json") {
		t.Errorf("argv = %q", argv)
	}
}

func TestClassifyHealthOneShots(t *testing.T) {
	oneShot := map[string]bool{"multi-sync-startup": true, "multi-sync-ready": true}
	cases := []struct {
		name      string
		raw       string
		wantReady bool
		wantFatal string
	}{
		{
			name: "completed_one_shots_count_as_ready",
			raw: "d-canton\trunning\thealthy\tcanton\t0\n" +
				"d-multi-sync-startup\texited\t\tmulti-sync-startup\t0\n" +
				"d-multi-sync-ready\texited\t\tmulti-sync-ready\t0\n",
			wantReady: true,
		},
		{
			name: "one_shot_waiting_on_dependency_keeps_polling",
			raw: "d-canton\trunning\thealthy\tcanton\t0\n" +
				"d-multi-sync-startup\trunning\t\tmulti-sync-startup\t0\n" +
				"d-multi-sync-ready\tcreated\t\tmulti-sync-ready\t0\n",
			wantReady: false,
		},
		{
			name: "one_shot_non_zero_exit_is_fatal",
			raw: "d-canton\trunning\thealthy\tcanton\t0\n" +
				"d-multi-sync-startup\texited\t\tmulti-sync-startup\t1\n",
			wantFatal: `one-shot service "multi-sync-startup" exited with code 1`,
		},
		{
			name: "long_running_service_exit_zero_is_still_fatal",
			raw: "d-canton\texited\t\tcanton\t0\n" +
				"d-multi-sync-startup\texited\t\tmulti-sync-startup\t0\n",
			wantFatal: `service "d-canton" is in state "exited"`,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ready, fatal := classifyHealth([]byte(tt.raw), oneShot)
			if tt.wantFatal != "" {
				if fatal == nil || !strings.Contains(fatal.Error(), tt.wantFatal) {
					t.Fatalf("fatal = %v, want %q", fatal, tt.wantFatal)
				}
				return
			}
			if fatal != nil {
				t.Fatalf("unexpected fatal: %v", fatal)
			}
			if ready != tt.wantReady {
				t.Errorf("ready = %v, want %v", ready, tt.wantReady)
			}
		})
	}
}

func TestWaitForHealthyAcceptsCompletedOneShots(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func([]string) (string, int) {
		return "d-canton\trunning\thealthy\tcanton\t0\n" +
			"d-multi-sync-startup\texited\t\tmulti-sync-startup\t0\n" +
			"d-multi-sync-ready\texited\t\tmulti-sync-ready\t0\n", 0
	}}
	c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory,
		OneShotServices: []string{"multi-sync-startup", "multi-sync-ready"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForHealthy(ctx); err != nil {
		t.Fatalf("WaitForHealthy with completed one-shots: %v", err)
	}
	if !strings.Contains(strings.Join(rec.argvs[0], " "), psRowFormat) {
		t.Errorf("health poll argv %v does not request service and exit code", rec.argvs[0])
	}
}

func TestWaitForHealthyAttachesFailedOneShotLogs(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func(argv []string) (string, int) {
		if strings.Contains(strings.Join(argv, " "), " logs ") {
			return "multi-sync-startup  | ERROR: synchronizer bootstrap failed\n", 0
		}
		return "d-canton\trunning\thealthy\tcanton\t0\n" +
			"d-multi-sync-startup\texited\t\tmulti-sync-startup\t3\n", 0
	}}
	c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory,
		OneShotServices: []string{"multi-sync-startup"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.WaitForHealthy(ctx)
	var failure *OneShotFailure
	if !errors.As(err, &failure) || failure.Service != "multi-sync-startup" || failure.ExitCode != 3 {
		t.Fatalf("WaitForHealthy error = %v, want a OneShotFailure for multi-sync-startup exit 3", err)
	}
	if !strings.Contains(err.Error(), "synchronizer bootstrap failed") {
		t.Errorf("error does not carry the log tail: %v", err)
	}
	last := strings.Join(rec.argvs[len(rec.argvs)-1], " ")
	if !strings.HasSuffix(last, "logs --no-color --tail 60 multi-sync-startup") {
		t.Errorf("log argv = %q", last)
	}
}

func TestAllBlockersAreSpliceStartingIgnoresCompletedOneShots(t *testing.T) {
	c := &ComposeRunner{OneShotServices: []string{"multi-sync-startup"}}
	raw := "d-canton\trunning\thealthy\tcanton\t0\n" +
		"d-multi-sync-startup\texited\t\tmulti-sync-startup\t0\n" +
		"d-splice\trunning\tstarting\tsplice\t0\n"
	if !c.allBlockersAreSpliceStarting([]byte(raw)) {
		t.Error("a completed one-shot must not block the splice readyz fallback")
	}
}

func TestFormatHealthSnapshotShowsExitCode(t *testing.T) {
	got := formatHealthSnapshot([]byte("d-multi-sync-startup\texited\t\tmulti-sync-startup\t2\nd-canton\trunning\thealthy\n"))
	if !strings.Contains(got, "exited (2)") || !strings.Contains(got, "d-canton") {
		t.Errorf("snapshot = %q", got)
	}
}

func TestWaitForHealthyWaitsForARunningOneShot(t *testing.T) {
	skipIfNoShell(t)
	const canton = "d-canton\trunning\thealthy\tcanton\t0\n"
	for name, tc := range map[string]struct {
		rows    string
		healthy bool
	}{
		"bootstrap still running":                      {canton + "d-multi-sync-startup\trunning\t\tmulti-sync-startup\t0\n", false},
		"bootstrap still running while splice starts":  {canton + "d-splice\trunning\tstarting\tsplice\t0\nd-multi-sync-startup\trunning\t\tmulti-sync-startup\t0\n", false},
		"bootstrap done":                               {canton + "d-multi-sync-startup\texited\t\tmulti-sync-startup\t0\n", true},
		"an open Canton console does not hold it back": {canton + "d-console\trunning\t\tconsole\t0\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			rec := &scriptedRecorder{script: func(argv []string) (string, int) {
				if slices.Contains(argv, "inspect") {
					return `["CMD","true"]`, 0
				}
				return tc.rows, 0
			}}
			c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory, OneShotServices: []string{"console", "multi-sync-startup"}}
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			if err := c.WaitForHealthy(ctx); (err == nil) != tc.healthy {
				t.Errorf("WaitForHealthy = %v, want healthy %v", err, tc.healthy)
			}
		})
	}
}

func TestUpBuildsOnRequestAndShowsWhyAOneShotFailed(t *testing.T) {
	skipIfNoShell(t)
	rows := "d-multi-sync-startup\texited\t\tmulti-sync-startup\t1\n"
	rec := &scriptedRecorder{script: func(argv []string) (string, int) {
		switch {
		case slices.Contains(argv, "up"):
			return "", 1
		case slices.Contains(argv, "logs"):
			return "Condition never became true within 10 minutes\n", 0
		}
		return rows, 0
	}}
	c := &ComposeRunner{ProjectName: "p", WorkDir: ".", commandFn: rec.factory, Build: true, OneShotServices: []string{"multi-sync-startup"}}
	err := c.Up(context.Background())
	var failure *OneShotFailure
	if !errors.As(err, &failure) || failure.Service != "multi-sync-startup" || !strings.Contains(err.Error(), "Condition never became true") {
		t.Errorf("Up = %v, want the failed one-shot with its log", err)
	}
	if got := strings.Join(rec.argvs[0], " "); !strings.HasSuffix(got, "up -d --build") {
		t.Errorf("up argv = %q", got)
	}
	rows = "d-canton\texited\t\tcanton\t1\n"
	c.Build, rec.argvs = false, nil
	if err := c.Up(context.Background()); err == nil || errors.As(err, &failure) && failure.Service == "canton" {
		t.Errorf("Up = %v, want the plain compose failure", err)
	}
	if got := strings.Join(rec.argvs[0], " "); !strings.HasSuffix(got, "up -d") {
		t.Errorf("up argv = %q", got)
	}
}
