//go:build integration

package localnet

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

const runIDSuffixLen = 6

func instanceName() string {
	return ciInstanceName(os.Getenv("GITHUB_RUN_ID"), os.Getenv("GITHUB_RUN_ATTEMPT"))
}

func ciInstanceName(runID, attempt string) string {
	if runID == "" {
		return "ci-local"
	}
	if len(runID) > runIDSuffixLen {
		runID = runID[len(runID)-runIDSuffixLen:]
	}
	if attempt == "" {
		attempt = "1"
	}
	return "ci-" + runID + "-" + attempt
}

func TestCIInstanceNameIsUniquePerRun(t *testing.T) {
	cases := []struct{ runID, attempt, want string }{
		{"", "", "ci-local"},
		{"", "3", "ci-local"},
		{"46258412643", "1", "ci-412643-1"},
		{"46258412643", "2", "ci-412643-2"},
		{"46146434693", "1", "ci-434693-1"},
		{"1234", "", "ci-1234-1"},
	}
	for _, c := range cases {
		got := ciInstanceName(c.runID, c.attempt)
		if got != c.want {
			t.Errorf("ciInstanceName(%q, %q) = %q, want %q", c.runID, c.attempt, got, c.want)
		}
		if err := registry.ValidateName(got); err != nil {
			t.Errorf("ciInstanceName(%q, %q) = %q is not a valid instance name: %v", c.runID, c.attempt, got, err)
		}
	}
}

func TestIntegrationUpStatusCredsDown(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test (skipped under -short)")
	}

	name := instanceName()
	_ = runDown(t, name)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	t.Logf("Bringing up instance %q (this can take 3-5 min)...", name)
	if code := RunUp(ctx, NewTextProgress(os.Stdout, os.Stderr), &UpOptions{Name: name}); code != ExitSuccess {
		t.Fatalf("up: exit %d", code)
	}
	defer func() {
		t.Logf("Tearing down instance %q...", name)
		_ = runDown(t, name)
	}()

	var statusOut bytes.Buffer
	if code := RunStatus(context.Background(), &statusOut, os.Stderr, &StatusOptions{Name: name, Format: "json"}); code != ExitSuccess {
		t.Fatalf("status: exit %d; stdout=%q", code, statusOut.String())
	}
	var inst types.Instance
	if err := json.Unmarshal(statusOut.Bytes(), &inst); err != nil {
		t.Fatalf("status output is not a types.Instance: %v\nbody=%q", err, statusOut.String())
	}
	if inst.Name != name {
		t.Errorf("status name = %q, want %q", inst.Name, name)
	}
	if inst.Status != string(registry.StatusRunning) {
		t.Errorf("status = %q, want %q\nfull instance: %s", inst.Status, registry.StatusRunning, statusOut.String())
	}
	if inst.LiveProbeFailed {
		t.Errorf("status could not probe docker compose: %s", statusOut.String())
	}
	if len(inst.Services) == 0 {
		t.Errorf("status lists no services: %s", statusOut.String())
	}
	for _, svc := range inst.Services {
		if !serviceReady(svc.State) {
			t.Errorf("service %s state = %q, want healthy or %s", svc.Name, svc.State, stateCompleted)
		}
	}
	if len(inst.Endpoints) == 0 {
		t.Errorf("status lists no endpoints: %s", statusOut.String())
	}

	var credsOut bytes.Buffer
	if code := RunCreds(&credsOut, os.Stderr, &CredsOptions{Name: name, Format: "json"}); code != ExitSuccess {
		t.Fatalf("creds: exit %d; stdout=%q", code, credsOut.String())
	}
	var creds []types.Credential
	if err := json.Unmarshal(credsOut.Bytes(), &creds); err != nil {
		t.Fatalf("creds output not JSON: %v\nbody=%q", err, credsOut.String())
	}
	gotRoles := make(map[string]bool, len(creds))
	for _, c := range creds {
		gotRoles[c.Role] = true
		if c.JWT == "" {
			t.Errorf("creds entry for %q has no jwt", c.Role)
		}
	}
	for _, role := range []string{"sv", "app-provider", "app-user"} {
		if !gotRoles[role] {
			t.Errorf("creds output missing role %q\ngot roles: %v", role, gotRoles)
		}
	}

	stateFile := registry.PathFor(name)
	if _, err := os.Stat(stateFile); err != nil {
		t.Errorf("state.json missing at %s: %v", stateFile, err)
	}
}

func serviceReady(state string) bool {
	return state == "healthy" || state == stateCompleted
}

func TestServiceReadyAcceptsCompletedOneShots(t *testing.T) {
	for state, want := range map[string]bool{
		"healthy":      true,
		stateCompleted: true,
		"syncing":      false,
		"unhealthy":    false,
		"exited":       false,
	} {
		if got := serviceReady(state); got != want {
			t.Errorf("serviceReady(%q) = %v, want %v", state, got, want)
		}
	}
}

func runDown(t *testing.T, name string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return RunDown(ctx, os.Stdout, os.Stderr, &DownOptions{Name: name})
}
