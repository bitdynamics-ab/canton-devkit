package check

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

func seedInstance(t *testing.T, name string) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	s := registry.NewState(name, "0.10.4")
	s.Status = registry.StatusRunning
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func reportWith(name string, results ...types.CheckResult) types.CheckReport {
	r := types.CheckReport{
		SchemaVersion: types.SchemaVersion,
		Target:        types.CheckTarget{Kind: registry.HostKindLocal, Name: name},
		Results:       results,
	}
	r.Summary, r.Overall = check.Summarize(results)
	return r
}

var (
	passed = types.CheckResult{ID: "host.docker", Suite: "host", Name: "Docker", Status: types.CheckPass, Message: "Docker 29.2.1 is running"}
	warned = types.CheckResult{ID: "ui.sv_ui", Suite: "ui", Name: "SV", Status: types.CheckWarn, Message: "no answer"}
	failed = types.CheckResult{ID: "participant.trader-1.ledger", Suite: "participant", Name: "trader-1 Ledger API", Status: types.CheckFail, Message: "the JSON Ledger API does not answer", Remediation: []string{"canton-devkit localnet logs lab --service canton"}}
)

func collecting(reports ...types.CheckReport) Deps {
	return Deps{CollectCheck: func(_ context.Context, name string, req check.Request) (types.CheckReport, error) {
		if name != "lab" {
			return types.CheckReport{}, registry.ErrNotFound
		}
		if slices.Contains(req.Only, "pqs") {
			return types.CheckReport{}, &check.UnknownSelectorError{Pattern: "pqs"}
		}
		if len(req.Only) > 0 && slices.Equal(req.Only, req.Skip) {
			return types.CheckReport{}, check.ErrNothingSelected
		}
		r := reports[0]
		if len(reports) > 1 {
			reports = reports[1:]
		}
		return r, nil
	}}
}

type recordingSink map[string]int

func (s recordingSink) Inc(chart, bucket string) { s[chart+" "+bucket]++ }
func (recordingSink) Persist()                   {}

func TestRun_ExitCodes(t *testing.T) {
	seedInstance(t, "lab")
	healthy, warning, broken := reportWith("lab", passed), reportWith("lab", passed, warned), reportWith("lab", passed, failed)
	for name, tt := range map[string]struct {
		deps   Deps
		opts   options
		code   int
		stdout string
		stderr string
	}{
		"healthy":                {collecting(healthy), options{Name: "lab", Format: "json"}, exitcode.ExitSuccess, `"overall": "healthy"`, ""},
		"the only instance":      {collecting(healthy), options{}, exitcode.ExitSuccess, "host.docker", ""},
		"a warning":              {collecting(warning), options{Name: "lab"}, exitcode.ExitSuccess, "no answer", ""},
		"a warning, strict":      {collecting(warning), options{Name: "lab", Strict: true}, exitcode.ExitCheckFailed, "no answer", ""},
		"a failure":              {collecting(broken), options{Name: "lab"}, exitcode.ExitCheckFailed, "canton-devkit localnet logs lab --service canton", ""},
		"unknown check":          {collecting(healthy), options{Name: "lab", Request: check.Request{Only: []string{"pqs"}}}, exitcode.ExitUserError, "", `no check matches "pqs"`},
		"unknown check, waiting": {collecting(healthy), options{Name: "lab", Wait: time.Hour, Request: check.Request{Only: []string{"pqs"}}}, exitcode.ExitUserError, "", `no check matches "pqs"`},
		"nothing left to check":  {collecting(healthy), options{Name: "lab", Request: check.Request{Only: []string{"ui"}, Skip: []string{"ui"}}}, exitcode.ExitUserError, "", "leave no check to run"},
		"unknown instance":       {collecting(healthy), options{Name: "nope"}, exitcode.ExitUserError, "", `"nope"`},
		"the checks cannot run": {Deps{CollectCheck: func(context.Context, string, check.Request) (types.CheckReport, error) {
			return types.CheckReport{}, errors.New("two checks named host.docker")
		}}, options{Name: "lab"}, exitcode.ExitRuntimeFailure, "", "two checks named host.docker"},
		"the report has no folder": {collecting(healthy), options{Name: "lab", JUnitFile: filepath.Join(t.TempDir(), "gone", "report.xml")}, exitcode.ExitRuntimeFailure, "", "--junit-file"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errw bytes.Buffer
			code := run(context.Background(), &out, &errw, tt.deps, tt.opts)
			if code != tt.code || !strings.Contains(out.String(), tt.stdout) || !strings.Contains(errw.String(), tt.stderr) {
				t.Errorf("exit %d, want %d\nstdout: %s\nstderr: %s", code, tt.code, out.String(), errw.String())
			}
		})
	}
}

func TestRun_WaitsUntilEveryCheckPasses(t *testing.T) {
	seedInstance(t, "lab")
	healthy, warning, broken := reportWith("lab", passed), reportWith("lab", warned), reportWith("lab", passed, failed)
	for name, tt := range map[string]struct {
		reports []types.CheckReport
		wait    time.Duration
		strict  bool
		code    int
		took    time.Duration
		retries int
	}{
		"back in time":            {[]types.CheckReport{broken, broken, healthy}, time.Minute, false, exitcode.ExitSuccess, 10 * time.Second, 2},
		"a warning keeps waiting": {[]types.CheckReport{warning, healthy}, time.Minute, true, exitcode.ExitSuccess, 5 * time.Second, 1},
		"never back":              {[]types.CheckReport{broken}, 12 * time.Second, false, exitcode.ExitTimeout, 12 * time.Second, 3},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var out, errw bytes.Buffer
				start := time.Now()
				code := run(context.Background(), &out, &errw, collecting(tt.reports...), options{Name: "lab", Wait: tt.wait, Strict: tt.strict})
				if code != tt.code || time.Since(start) != tt.took {
					t.Errorf("exit %d after %s, want %d after %s", code, time.Since(start), tt.code, tt.took)
				}
				if got := strings.Count(errw.String(), "lab: 1 failed, retrying until "); got != tt.retries {
					t.Errorf("%d retries, want %d: %s", got, tt.retries, errw.String())
				}
				if strings.Count(out.String(), "Docker 29.2.1") > 1 {
					t.Errorf("more than one report is printed:\n%s", out.String())
				}
			})
		})
	}
}

func TestRun_AnInterruptEndsTheWait(t *testing.T) {
	seedInstance(t, "lab")
	broken := reportWith("lab", failed)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		defer cancel()
		var out, errw bytes.Buffer
		if code := run(ctx, &out, &errw, collecting(broken), options{Name: "lab", Wait: time.Hour}); code != exitcode.ExitTimeout || out.Len() > 0 {
			t.Errorf("exit %d\n%s%s", code, out.String(), errw.String())
		}
	})
}

func TestRun_WritesTheJUnitFileBesideAnyFormat(t *testing.T) {
	seedInstance(t, "lab")
	file := filepath.Join(t.TempDir(), "report.xml")
	var out, errw bytes.Buffer
	if code := run(context.Background(), &out, &errw, collecting(reportWith("lab", passed, failed)), options{Name: "lab", Format: "json", JUnitFile: file}); code != exitcode.ExitCheckFailed {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), `name="canton-devkit check"`) || !strings.Contains(string(data), "does not answer") {
		t.Errorf("%v\n%s", err, data)
	}
}

func TestRun_CountsFailuresWithoutNames(t *testing.T) {
	seedInstance(t, "lab")
	recorded := recordingSink{}
	telemetry.Install(recorded)
	t.Cleanup(func() { telemetry.Install(nil) })
	var out, errw bytes.Buffer
	run(context.Background(), &out, &errw, collecting(reportWith("lab", passed, warned, failed)), options{Name: "lab"})
	if len(recorded) != 1 || recorded["dpm/check_fail participant.ledger"] != 1 {
		t.Errorf("recorded %v", recorded)
	}
}

func TestTelemetryID_DropsNames(t *testing.T) {
	for id, want := range map[string]string{
		"host.docker":                        "host.docker",
		"participant.trader-1.synchronizers": "participant.synchronizers",
		"validator.alpha.readyz":             "validator.readyz",
		"ui.app_provider_ui":                 "ui.app_provider_ui",
		"config.vetting.assets.alpha.global": "config.vetting",
	} {
		if got := telemetryID(id); got != want {
			t.Errorf("telemetryID(%q) = %q, want %q", id, got, want)
		}
	}
}
