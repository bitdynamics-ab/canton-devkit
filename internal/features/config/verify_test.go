package config

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network/networktest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestVerify(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seed := func(name string, status registry.Status, fromFile bool) *registry.State {
		t.Helper()
		s := registry.NewState(name, "0.11.0")
		s.Status, s.DataDir = status, registry.DataDirFor(name)
		if fromFile {
			yaml := []byte("version: 1\nspliceVersion: 0.11.0\nvalidators: [{name: bank, parties: [{hint: alice}]}]\n")
			file, _ := localnetconfig.Parse(yaml)
			plan, _ := localnetconfig.NewPlan(file, localnetconfig.PlanInput{Instance: name})
			if err := localnetconfig.Save(s.DataDir, &localnetconfig.Input{YAML: yaml}, plan); err != nil {
				t.Fatal(err)
			}
			s.Topology = &registry.Topology{ConfigDigest: plan.Digest}
		}
		if err := registry.Write(s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	seed("lab", registry.StatusRunning, true)
	seed("asleep", registry.StatusStopped, true)
	seed("plain", registry.StatusRunning, false)
	bank := networktest.New("bank", "global")
	prev, prevRetry := openNetwork, verifyRetry
	t.Cleanup(func() { openNetwork, verifyRetry = prev, prevRetry })
	openNetwork = func(*registry.State) configNetwork {
		return networktest.Network{"sv": networktest.New("sv", "global"), "bank": bank}
	}
	verifyRetry = networktest.Retry
	srv := newServer(t)

	check := func(name, format string, wantExit int, wantText string, wantHTTP int) string {
		t.Helper()
		var out, errw bytes.Buffer
		if code := runVerify(context.Background(), &out, &errw, name, format); code != wantExit || !strings.Contains(out.String()+errw.String(), wantText) {
			t.Errorf("%s: exit = %d, want %d and %q\n%s%s", name, code, wantExit, wantText, out.String(), errw.String())
		}
		resp, err := http.Post(srv.URL+"/api/instances/"+name+"/config/verify", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != wantHTTP {
			t.Errorf("%s: HTTP %d, want %d", name, resp.StatusCode, wantHTTP)
		}
		return out.String()
	}
	check("lab", "table", exitcode.ExitCheckFailed, "2 passed, 0 warnings, 1 failed", http.StatusOK)
	bank.Parties["alice::bank"] = []string{"global::id"}
	check("lab", "table", exitcode.ExitSuccess, "3 passed, 0 warnings, 0 failed", http.StatusOK)
	var report types.LocalNetConfigVerifyResponse
	if err := json.Unmarshal([]byte(check("lab", "json", exitcode.ExitSuccess, `"ok": true`, http.StatusOK)), &report); err != nil || report.Instance != "lab" || len(report.Checks) != 3 {
		t.Errorf("report = %+v, %v", report, err)
	}
	check("ghost", "table", exitcode.ExitUserError, "Cannot check ghost", http.StatusNotFound)
	check("plain", "table", exitcode.ExitUserError, "not started from a LocalNet config file", http.StatusConflict)
	check("asleep", "table", exitcode.ExitUserError, "it is stopped, not running", http.StatusConflict)
	check("Bad_Name", "table", exitcode.ExitRuntimeFailure, "Cannot check", http.StatusBadRequest)
}
