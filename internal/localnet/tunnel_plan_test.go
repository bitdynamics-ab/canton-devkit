package localnet

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/remote/tunnel"
)

func seedTunnelInstance(t *testing.T, name string, status registry.Status, remote string) {
	t.Helper()
	s := registry.NewState(name, "0.10.4")
	s.Status = status
	s.Ports = map[string]int{"app_user_ui": 63301, "participant_json_alpha": 55146}
	if remote != "" {
		s.Topology = &registry.Topology{Digest: "sha256:abc", Applied: "sha256:abc"}
		dir := TopologyDir(name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		yaml := "version: 1\nname: " + name + "\nspliceVersion: 0.10.4\nremote:\n" + remote
		if err := os.WriteFile(filepath.Join(dir, TopologyInputFile), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func TestTunnelPlan_TakesTheLoginFromTheRemoteBlock(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedTunnelInstance(t, "vps", registry.StatusRunning, "  host: 203.0.113.10\n  user: deploy\n  port: 2222\n  identityFile: ~/.ssh/vps\n")

	plan, err := TunnelPlan("vps", tunnel.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Target != "deploy@203.0.113.10" || len(plan.Forwards) != 2 || !plan.Forwards[0].Required || plan.Forwards[1].Class != tunnel.ClassJSONLedger {
		t.Fatalf("plan %+v", plan)
	}
	want := "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:63301:127.0.0.1:63301 -L 127.0.0.1:55146:127.0.0.1:55146 -p 2222 -i ~/.ssh/vps deploy@203.0.113.10"
	if plan.Command != want {
		t.Fatalf("command\n got %s\nwant %s", plan.Command, want)
	}

	plan, err = TunnelPlan("vps", tunnel.Target{Destination: "me@other"})
	if err != nil || plan.Target != "me@other" || strings.Contains(plan.Command, "2222") {
		t.Fatalf("an explicit login replaces the whole remote block: %+v, %v", plan, err)
	}
}

func TestTunnelPlan_LeavesOutTheGatewaysOfRolesThatAreOff(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("lab", "0.10.4")
	s.Ports = map[string]int{"app_user_ui": 63301, "app_provider_ui": 63302, "sv_ui": 63303, "participant_json_alpha": 55146}
	s.Topology = &registry.Topology{Participants: []registry.Participant{{Name: "sv", UIPortKey: "sv_ui"}, {Name: "alpha"}}}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	plan, err := TunnelPlan("lab", tunnel.Target{})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, f := range plan.Forwards {
		keys = append(keys, f.Key)
	}
	if strings.Join(keys, ",") != "sv_ui,participant_json_alpha" {
		t.Fatalf("forwards %v", keys)
	}
}

func TestRunTunnelPlan(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedTunnelInstance(t, "plain", registry.StatusStopped, "")
	if err := registry.Write(registry.NewState("fresh", "0.10.4")); err != nil {
		t.Fatal(err)
	}

	var out, errw bytes.Buffer
	if code := RunTunnelPlan(&out, &errw, TunnelPlanOptions{Name: "plain"}); code != ExitSuccess {
		t.Fatalf("code %d: %s", code, errw.String())
	}
	if !strings.HasPrefix(out.String(), "ssh -N \\\n") || !strings.HasSuffix(out.String(), "  <user>@<host>\n") {
		t.Errorf("stdout %q", out.String())
	}
	if !strings.Contains(errw.String(), "warning: plain is stopped") || !strings.Contains(errw.String(), "Replace <user>@<host>") {
		t.Errorf("stderr %q", errw.String())
	}

	out.Reset()
	errw.Reset()
	if code := RunTunnelPlan(&out, &errw, TunnelPlanOptions{Name: "plain", Format: "json", Target: tunnel.Target{Destination: "vps"}}); code != ExitSuccess {
		t.Fatalf("json code %d: %s", code, errw.String())
	}
	var plan types.TunnelPlanResponse
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || plan.Target != "vps" || plan.SchemaVersion != types.SchemaVersion || len(plan.Forwards) != 2 {
		t.Errorf("json %s: %v", out.String(), err)
	}

	for _, tc := range []struct {
		opts TunnelPlanOptions
		want string
	}{
		{TunnelPlanOptions{Name: "missing"}, `instance "missing" not registered`},
		{TunnelPlanOptions{Name: "fresh"}, "fresh: the instance has no published ports yet; start it with `canton-devkit localnet start fresh`"},
		{TunnelPlanOptions{Name: "plain", Target: tunnel.Target{Destination: "-oProxyCommand=x"}}, "is not [user@]host"},
	} {
		out.Reset()
		errw.Reset()
		if code := RunTunnelPlan(&out, &errw, tc.opts); code != ExitUserError || !strings.Contains(errw.String(), tc.want) || out.Len() != 0 {
			t.Errorf("%+v: code %d, stderr %q, stdout %q", tc.opts, code, errw.String(), out.String())
		}
	}
}
