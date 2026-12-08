package observability

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
)

func TestObsComponentFlags_Selected(t *testing.T) {
	cases := []struct {
		name     string
		prom     bool
		graf     bool
		wantProm bool
		wantGraf bool
	}{
		{"neither flag means both", false, false, true, true},
		{"prometheus only", true, false, true, false},
		{"grafana only", false, true, false, true},
		{"both flags", true, true, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := obsComponentFlags{prometheus: tc.prom, grafana: tc.graf}
			p, g := f.selected()
			if p != tc.wantProm || g != tc.wantGraf {
				t.Errorf("selected() = (%v,%v), want (%v,%v)", p, g, tc.wantProm, tc.wantGraf)
			}
		})
	}
}

func seedObsInstance(t *testing.T, name string, status registry.Status, ports map[string]int) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Status = status
	if ports != nil {
		s.Ports = ports
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func TestObservabilityStatus_TextOff(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedObsInstance(t, "demo", registry.StatusRunning, map[string]int{})

	cmd := Command(stubDeps(t))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"status", "--name", "demo"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("status: %v (stderr=%q)", err, errBuf.String())
	}
	s := out.String()
	if !strings.Contains(strings.ToLower(s), "observability · demo") {
		t.Errorf("status text missing the section header\n%s", s)
	}
	for _, want := range []string{"Prometheus", "Grafana", "off", "enable with"} {
		if !strings.Contains(s, want) {
			t.Errorf("status text missing %q\n%s", want, s)
		}
	}
}

func TestObservabilityStatus_JSONOn(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedObsInstance(t, "demo", registry.StatusRunning, map[string]int{
		"prometheus_ui": 19090,
		"grafana_ui":    13000,
	})
	deps := stubDeps(t)
	deps.ReadObservabilityState = func(*registry.State) sidecars.State {
		return sidecars.State{Prometheus: true, Grafana: true, PrometheusPort: 19090, GrafanaPort: 13000}
	}

	cmd := Command(deps)
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"status", "--name", "demo", "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("status json: %v (stderr=%q)", err, errBuf.String())
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out.String())
	}
	if got["prometheus"] != true || got["grafana"] != true {
		t.Errorf("expected both on, got %v", got)
	}
	if got["grafana_url"] != "http://localhost:13000/d/canton-localnet-v1" {
		t.Errorf("grafana_url = %v, want deep link", got["grafana_url"])
	}
	if got["prometheus_ui"].(float64) != 19090 {
		t.Errorf("prometheus_ui = %v, want 19090", got["prometheus_ui"])
	}
}

func TestObservabilityEnable_RejectsNotRunning(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedObsInstance(t, "demo", registry.StatusStopped, map[string]int{})

	cmd := Command(stubDeps(t))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"enable", "--name", "demo"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected an error enabling observability on a stopped instance")
	}
	var ec exitcode.ExitCodeError
	if !errors.As(err, &ec) || int(ec) != exitcode.ExitUserError {
		t.Fatalf("expected ExitUserError, got %v", err)
	}
	if !strings.Contains(errBuf.String(), "is not running") {
		t.Errorf("expected not-running message, got %q", errBuf.String())
	}
}

func TestObservabilityEnable_UnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	cmd := Command(stubDeps(t))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"enable", "--name", "ghost"})
	err := cmd.Execute()
	var ec exitcode.ExitCodeError
	if !errors.As(err, &ec) || int(ec) != exitcode.ExitUserError {
		t.Fatalf("expected ExitUserError for unknown instance, got %v (stderr=%q)", err, errBuf.String())
	}
}
