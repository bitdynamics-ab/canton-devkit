//go:build integration

package localnet

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
)

const (
	runIDSuffixLen   = 6
	spliceImageRepo  = "ghcr.io/digital-asset/decentralized-canton-sync/docker/"
	spliceVersionEnv = "DEVKIT_IT_SPLICE"
)

func spliceUnderTest() string {
	return cmp.Or(os.Getenv(spliceVersionEnv), splice.LatestAlias)
}

func spliceImageMismatches(digests map[string]string, tag string) []string {
	var bad []string
	found := map[string]bool{}
	for ref := range digests {
		image, ok := strings.CutPrefix(ref, spliceImageRepo)
		if !ok {
			continue
		}
		name, got, _ := strings.Cut(image, ":")
		found[name] = true
		if got != tag {
			bad = append(bad, ref)
		}
	}
	for _, name := range []string{"canton", "splice-app"} {
		if !found[name] {
			bad = append(bad, spliceImageRepo+name+" is not running")
		}
	}
	slices.Sort(bad)
	return bad
}

func TestSpliceImageMismatches(t *testing.T) {
	running := map[string]string{
		spliceImageRepo + "canton:0.10.2":     "sha256:a",
		spliceImageRepo + "splice-app:0.10.2": "sha256:b",
		"postgres:17":                         "sha256:c",
	}
	if bad := spliceImageMismatches(running, "0.10.2"); len(bad) != 0 {
		t.Errorf("matching images reported %v", bad)
	}
	if bad := spliceImageMismatches(running, "0.9.4"); !slices.Equal(bad, []string{spliceImageRepo + "canton:0.10.2", spliceImageRepo + "splice-app:0.10.2"}) {
		t.Errorf("other tag reported %v", bad)
	}
	if bad := spliceImageMismatches(map[string]string{"postgres:17": "sha256:c"}, "0.10.2"); len(bad) != 2 {
		t.Errorf("missing Splice images reported %v", bad)
	}
}

func logComposeTail(t *testing.T, name string) {
	t.Helper()
	st, err := registry.Read(name)
	if err != nil || st.ComposeProject == "" {
		t.Logf("no compose project for %s: %v", name, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "docker", "compose", "-p", st.ComposeProject, "logs", "--no-color", "--tail", "200").CombinedOutput()
	t.Logf("docker compose -p %s logs --tail 200:\n%s", st.ComposeProject, out)
}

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
	tag := spliceUnderTest()
	_ = runDown(t, name)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	defer func() {
		if t.Failed() {
			logComposeTail(t, name)
		}
		t.Logf("Tearing down instance %q...", name)
		_ = runDown(t, name)
	}()
	t.Logf("Bringing up instance %q on Splice %s (this can take 3-5 min)...", name, tag)
	if code := RunUp(ctx, NewTextProgress(os.Stdout, os.Stderr), &UpOptions{Name: name, Version: tag}); code != ExitSuccess {
		t.Fatalf("up: exit %d", code)
	}

	t.Run("SpliceVersion", func(t *testing.T) {
		st, err := registry.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		if st.SpliceVersion != tag {
			t.Errorf("state records Splice %q, want %q", st.SpliceVersion, tag)
		}
		if bad := spliceImageMismatches(st.ImageDigests, tag); len(bad) != 0 {
			t.Errorf("containers do not run Splice %s: %v", tag, bad)
		}
	})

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
