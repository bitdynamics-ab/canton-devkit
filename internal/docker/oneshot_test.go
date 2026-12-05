package docker

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func tailAfter(argv []string, verb string) []string {
	i := slices.Index(argv, verb)
	if i < 0 {
		return nil
	}
	return argv[i:]
}

func TestUpExceptStartsEveryOtherService(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func(args []string) (string, int) {
		if slices.Contains(args, "config") {
			return "canton\nsplice\nmulti-sync-startup\nmulti-sync-ready\n", 0
		}
		return "", 0
	}}
	c := &ComposeRunner{ProjectName: "p", WorkDir: t.TempDir(), commandFn: rec.factory}
	if err := c.UpExcept(context.Background(), "multi-sync-startup", "multi-sync-ready"); err != nil {
		t.Fatalf("UpExcept: %v", err)
	}
	if len(rec.argvs) != 2 {
		t.Fatalf("calls = %v", rec.argvs)
	}
	if got := tailAfter(rec.argvs[0], "config"); !reflect.DeepEqual(got, []string{"config", "--services"}) {
		t.Errorf("services argv = %v", rec.argvs[0])
	}
	if got := tailAfter(rec.argvs[1], "up"); !reflect.DeepEqual(got, []string{"up", "-d", "canton", "splice"}) {
		t.Errorf("up argv = %v", rec.argvs[1])
	}
}

func TestUpExceptRefusesAnEmptySelection(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func([]string) (string, int) { return "multi-sync-ready\n", 0 }}
	c := &ComposeRunner{ProjectName: "p", WorkDir: t.TempDir(), commandFn: rec.factory}
	err := c.UpExcept(context.Background(), "multi-sync-ready")
	if err == nil || !strings.Contains(err.Error(), "no services left") {
		t.Fatalf("err = %v", err)
	}
	if len(rec.argvs) != 1 {
		t.Errorf("up must not run: %v", rec.argvs)
	}
}

func TestStartServicesAndStartOneShotArgv(t *testing.T) {
	rec := &recorder{}
	c := runnerForWiring(t, rec)
	_ = c.StartServices(context.Background(), "canton", "splice")
	_ = c.StartOneShot(context.Background(), "multi-sync-ready")
	if len(rec.calls) != 2 {
		t.Fatalf("calls = %d", len(rec.calls))
	}
	if got := tailAfter(argvOf(rec.calls[0]), "start"); !reflect.DeepEqual(got, []string{"start", "canton", "splice"}) {
		t.Errorf("start argv = %v", argvOf(rec.calls[0]))
	}
	want := []string{"up", "-d", "--no-recreate", "--build", "multi-sync-ready"}
	if got := tailAfter(argvOf(rec.calls[1]), "up"); !reflect.DeepEqual(got, want) {
		t.Errorf("one-shot argv = %v", argvOf(rec.calls[1]))
	}
	assertArgvContains(t, argvOf(rec.calls[1]), []string{"-p", "canton-test", "-f", "overlay.yaml", "--env-file", "compose.env"}, "StartOneShot")
}

func TestOneShotProgress(t *testing.T) {
	services := []string{"multi-sync-startup", "multi-sync-ready"}
	row := func(service, state, exit string) string {
		return "p-" + service + "-1\t" + state + "\t\t" + service + "\t" + exit + "\n"
	}
	cases := []struct {
		name    string
		raw     string
		done    bool
		failure *OneShotFailure
	}{
		{"not created yet", row("canton", "running", "0"), false, nil},
		{"still running", row("multi-sync-startup", "running", "0") + row("multi-sync-ready", "created", "0"), false, nil},
		{"one finished", row("multi-sync-startup", "exited", "0") + row("multi-sync-ready", "running", "0"), false, nil},
		{"both finished", row("multi-sync-startup", "exited", "0") + row("multi-sync-ready", "exited", "0"), true, nil},
		{"startup failed", row("multi-sync-startup", "exited", "1") + row("multi-sync-ready", "created", "0"), false, &OneShotFailure{Service: "multi-sync-startup", ExitCode: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done, failure := oneShotProgress([]byte(tc.raw), services)
			if done != tc.done || !reflect.DeepEqual(failure, tc.failure) {
				t.Errorf("got done=%v failure=%+v, want done=%v failure=%+v", done, failure, tc.done, tc.failure)
			}
		})
	}
}

func TestWaitForOneShotsReturnsWhenAllExitCleanly(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func([]string) (string, int) {
		return "p-a-1\texited\t\ta\t0\np-b-1\texited\t\tb\t0\n", 0
	}}
	c := &ComposeRunner{ProjectName: "p", WorkDir: t.TempDir(), commandFn: rec.factory}
	if err := c.WaitForOneShots(context.Background(), "a", "b"); err != nil {
		t.Fatalf("WaitForOneShots: %v", err)
	}
	if got := tailAfter(rec.argvs[0], "ps"); !reflect.DeepEqual(got, []string{"ps", "--all", "--format", psRowFormat}) {
		t.Errorf("ps argv = %v", rec.argvs[0])
	}
}

func TestWaitForOneShotsAttachesTheFailedServiceLogs(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func(args []string) (string, int) {
		if slices.Contains(args, "logs") {
			return "synchronizer has already been initialized for synchronizer app-synchronizer\n", 0
		}
		return "p-a-1\texited\t\ta\t1\n", 0
	}}
	c := &ComposeRunner{ProjectName: "p", WorkDir: t.TempDir(), commandFn: rec.factory}
	err := c.WaitForOneShots(context.Background(), "a")
	var failure *OneShotFailure
	if !errors.As(err, &failure) || failure.Service != "a" || failure.ExitCode != 1 {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "already been initialized") {
		t.Errorf("error should carry the service log: %v", err)
	}
	if got := tailAfter(rec.argvs[1], "logs"); !reflect.DeepEqual(got, []string{"logs", "--no-color", "--tail", "60", "a"}) {
		t.Errorf("logs argv = %v", rec.argvs[1])
	}
}

func TestWaitForOneShotsStopsWhenTheContextEnds(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func([]string) (string, int) { return "p-a-1\trunning\t\ta\t0\n", 0 }}
	c := &ComposeRunner{ProjectName: "p", WorkDir: t.TempDir(), commandFn: rec.factory}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := c.WaitForOneShots(ctx, "a")
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "timed out waiting for a") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartOneShotAttachesLogsOfAFailedDependency(t *testing.T) {
	skipIfNoShell(t)
	rec := &scriptedRecorder{script: func(args []string) (string, int) {
		switch {
		case slices.Contains(args, "up"):
			return "", 1
		case slices.Contains(args, "logs"):
			return "bootstrap error line\n", 0
		default:
			return "p-multi-sync-startup-1\texited\t\tmulti-sync-startup\t1\n", 0
		}
	}}
	c := &ComposeRunner{
		ProjectName:     "p",
		WorkDir:         t.TempDir(),
		OneShotServices: []string{"multi-sync-startup"},
		commandFn:       rec.factory,
	}
	err := c.StartOneShot(context.Background(), "multi-sync-ready")
	var failure *OneShotFailure
	if !errors.As(err, &failure) || failure.Service != "multi-sync-startup" {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "bootstrap error line") || !strings.Contains(err.Error(), "docker compose up multi-sync-ready failed") {
		t.Errorf("err = %v", err)
	}
}
