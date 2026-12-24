//go:build integration

package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func instanceName() string {
	if v := os.Getenv("GITHUB_RUN_ATTEMPT"); v != "" {
		return "ci-" + v
	}
	return "ci-local"
}

func TestIntegrationUpStatusCredsDown(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test (skipped under -short)")
	}
	t.Setenv("CANTON_DEVKIT_REGISTRY", "")

	name := instanceName()

	if code := RunRemove(context.Background(), os.Stdout, os.Stderr, &RemoveOptions{Name: name, Force: true}); code != exitcode.ExitSuccess {
		t.Fatalf("remove leftover instance: exit %d", code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	t.Logf("Bringing up instance %q (this can take 3-5 min)...", name)
	if code := RunUp(ctx, progress.NewTextProgress(os.Stdout, os.Stderr), &UpOptions{Name: name}); code != exitcode.ExitSuccess {
		t.Fatalf("up: exit %d", code)
	}
	defer func() {
		t.Logf("Tearing down instance %q...", name)
		_ = runDown(t, name)
	}()

	var statusOut bytes.Buffer
	if code := RunStatus(context.Background(), &statusOut, os.Stderr, &StatusOptions{Name: name, Format: "json"}); code != exitcode.ExitSuccess {
		t.Fatalf("status: exit %d; stdout=%q", code, statusOut.String())
	}
	var inst types.Instance
	if err := json.Unmarshal(statusOut.Bytes(), &inst); err != nil {
		t.Fatalf("status output not an api Instance: %v\nbody=%q", err, statusOut.String())
	}
	if inst.Status != "running" {
		t.Errorf("expected status=running, got %q\nfull instance: %+v", inst.Status, inst)
	}

	captured, err := registry.Read(name)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	for _, role := range []string{"sv", "app-provider", "app-user"} {
		if captured.Credentials[role].JWT == "" {
			t.Errorf("no JWT captured for role %q\ngot credentials: %v", role, captured.Credentials)
		}
	}

	stateFile := filepath.Join(os.Getenv("HOME"), ".canton-devkit", "localnet", name, "state.json")
	if _, err := os.Stat(stateFile); err != nil {
		t.Errorf("state.json missing at %s: %v", stateFile, err)
	}
}

func runDown(t *testing.T, name string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return RunDown(ctx, os.Stdout, os.Stderr, &DownOptions{Name: name})
}
