package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network/networktest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type configLab struct {
	srv  *httptest.Server
	bank *networktest.Node
}

func newConfigLab(t *testing.T) *configLab {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	lab := &configLab{srv: newServer(t), bank: networktest.New("bank", "global")}
	prev, prevRetry := openNetwork, verifyRetry
	t.Cleanup(func() { openNetwork, verifyRetry = prev, prevRetry })
	openNetwork = func(*registry.State) configNetwork {
		return networktest.Network{"sv": networktest.New("sv", "global"), "bank": lab.bank}
	}
	verifyRetry = networktest.Retry
	return lab
}

func seed(t *testing.T, name string, status registry.Status, change func(*registry.State)) {
	t.Helper()
	s := registry.NewState(name, "0.11.0")
	s.Status, s.DataDir = status, registry.DataDirFor(name)
	yaml := []byte("version: 1\nspliceVersion: 0.11.0\nvalidators: [{name: bank, parties: [{hint: alice}]}]\n")
	file, _ := localnetconfig.Parse(yaml)
	plan, _ := localnetconfig.NewPlan(file, localnetconfig.PlanInput{Instance: name})
	if err := localnetconfig.Save(s.DataDir, &localnetconfig.Input{YAML: yaml}, plan); err != nil {
		t.Fatal(err)
	}
	s.Topology = &registry.Topology{ConfigDigest: plan.Digest, ConfigStarted: true}
	if change != nil {
		change(s)
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func verifyCLI(t *testing.T, ctx context.Context, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	cmd := verifyCommand()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.ExecuteContext(ctx)
	var code exitcode.ExitCodeError
	if err != nil && !errors.As(err, &code) {
		t.Fatalf("%v: %v", args, err)
	}
	return int(code), out.String()
}

func (l *configLab) post(t *testing.T, name string) (int, string) {
	t.Helper()
	resp, err := http.Post(l.srv.URL+"/api/instances/"+name+"/config/verify", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestVerify_ReportsTheSameThroughTheCommandAndTheAPI(t *testing.T) {
	lab := newConfigLab(t)
	seed(t, "lab", registry.StatusRunning, nil)
	for _, tc := range []struct {
		exit   int
		ok     bool
		passed int
		text   string
	}{
		{exitcode.ExitCheckFailed, false, 2, "2 passed, 0 warnings, 1 failed"},
		{exitcode.ExitSuccess, true, 3, "3 passed, 0 warnings, 0 failed"},
	} {
		if tc.ok {
			lab.bank.Parties["alice::bank"] = []string{"global::id"}
		}
		if code, out := verifyCLI(t, context.Background()); code != tc.exit || !strings.Contains(out, tc.text) {
			t.Errorf("exit = %d, want %d and %q\n%s", code, tc.exit, tc.text, out)
		}
		code, printed := verifyCLI(t, context.Background(), "lab", "--format", "json")
		status, body := lab.post(t, "lab")
		if code != tc.exit || status != http.StatusOK || printed != body {
			t.Errorf("exit = %d, HTTP %d\n%s\n%s", code, status, printed, body)
		}
		var report types.LocalNetConfigVerifyResponse
		if err := json.Unmarshal([]byte(body), &report); err != nil || report.Instance != "lab" || report.OK != tc.ok || report.Passed != tc.passed || len(report.Checks) != 3 {
			t.Errorf("report = %+v, %v", report, err)
		}
	}
}

func TestVerify_ChecksOnlyWhatMayRun(t *testing.T) {
	lab := newConfigLab(t)
	notStarted := func(s *registry.State) { s.Topology.ConfigStarted = false }
	for name, tc := range map[string]struct {
		status  registry.Status
		change  func(*registry.State)
		checked bool
	}{
		"running":              {registry.StatusRunning, nil, true},
		"partial":              {registry.StatusPartial, nil, true},
		"failed after a start": {registry.StatusFailed, nil, true},
		"failed before it":     {registry.StatusFailed, notStarted, false},
		"creating":             {registry.StatusCreating, nil, false},
		"stopping":             {registry.StatusStopping, nil, false},
		"stopped":              {registry.StatusStopped, nil, false},
		"paused":               {registry.StatusPaused, nil, false},
		"unknown":              {"hibernating", nil, false},
		"empty":                {"", nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			seed(t, "lab", tc.status, tc.change)
			code, out := verifyCLI(t, context.Background(), "lab")
			status, body := lab.post(t, "lab")
			if tc.checked {
				if code != exitcode.ExitCheckFailed || status != http.StatusOK {
					t.Errorf("exit = %d, HTTP %d\n%s", code, status, out)
				}
				return
			}
			if code != exitcode.ExitUserError || !strings.Contains(out, "no running LocalNet to check") || status != http.StatusConflict || !strings.Contains(body, "CONFIG_NOT_CHECKABLE") {
				t.Errorf("exit = %d, HTTP %d\n%s%s", code, status, out, body)
			}
		})
	}
}

func TestVerify_Refuses(t *testing.T) {
	lab := newConfigLab(t)
	if code, out := verifyCLI(t, context.Background()); code != exitcode.ExitUserError || !strings.Contains(out, "no LocalNet instances registered") {
		t.Errorf("no instance: exit = %d\n%s", code, out)
	}
	seed(t, "lab", registry.StatusRunning, nil)
	seed(t, "plain", registry.StatusRunning, func(s *registry.State) { s.Topology = nil })
	seed(t, "damaged", registry.StatusRunning, func(s *registry.State) { s.DataDir = t.TempDir() })
	for _, tc := range []struct {
		args []string
		exit int
		text string
		http int
	}{
		{nil, exitcode.ExitUserError, "localnet config verify <name>`", 0},
		{[]string{"lab", "--format", "xml"}, exitcode.ExitUserError, "xml", 0},
		{[]string{"ghost"}, exitcode.ExitUserError, "Cannot check ghost", http.StatusNotFound},
		{[]string{"plain"}, exitcode.ExitUserError, "not started from a LocalNet config file", http.StatusConflict},
		{[]string{"damaged"}, exitcode.ExitRuntimeFailure, "Cannot check damaged", http.StatusInternalServerError},
		{[]string{"Bad_Name"}, exitcode.ExitUserError, "must be a DNS label", http.StatusBadRequest},
	} {
		code, out := verifyCLI(t, context.Background(), tc.args...)
		if code != tc.exit || !strings.Contains(out, tc.text) || strings.Contains(out, "--name") {
			t.Errorf("%v: exit = %d, want %d and %q\n%s", tc.args, code, tc.exit, tc.text, out)
		}
		if tc.http == 0 {
			continue
		}
		if status, body := lab.post(t, tc.args[0]); status != tc.http {
			t.Errorf("%v: HTTP %d, want %d\n%s", tc.args, status, tc.http, body)
		}
	}
}

func TestVerify_Interrupted(t *testing.T) {
	newConfigLab(t)
	seed(t, "lab", registry.StatusRunning, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code, out := verifyCLI(t, ctx, "lab"); code != exitcode.ExitTimeout || out != "Interrupted\n" {
		t.Errorf("exit = %d\n%s", code, out)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/instances/lab/config/verify", nil)
	req.SetPathValue("name", "lab")
	handleVerify(rec, req)
	if rec.Body.Len() > 0 {
		t.Errorf("answered a request that was gone: %s", rec.Body)
	}
}
