package localnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

type fakeLedger struct {
	connected []string
	rejectJWT bool
	notReady  bool
}

func (f *fakeLedger) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/validator/readyz" {
		if f.notReady {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	if r.Header.Get("Authorization") != "Bearer alpha-token" || (f.rejectJWT && r.URL.Path == "/v2/authenticated-user") {
		http.Error(w, `{"code":"UNAUTHENTICATED"}`, http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/v2/version":
		_, _ = w.Write([]byte(`{"version":"3.7.5"}`))
	case "/v2/authenticated-user":
		_, _ = w.Write([]byte(`{"user":{"id":"alpha-admin"}}`))
	case "/v2/state/connected-synchronizers":
		var out struct {
			Connected []map[string]string `json:"connectedSynchronizers"`
		}
		for _, alias := range f.connected {
			out.Connected = append(out.Connected, map[string]string{"synchronizerAlias": alias, "synchronizerId": alias + "::1220"})
		}
		_ = json.NewEncoder(w).Encode(out)
	default:
		http.NotFound(w, r)
	}
}

func checkLab(t *testing.T, ledger *fakeLedger) (*registry.State, instanceProbes) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := httptest.NewServer(ledger)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	s := registry.NewState("lab", "0.10.4")
	s.Status = registry.StatusRunning
	s.DataDir = t.TempDir()
	s.Ports = map[string]int{
		registry.ParticipantPortKey(registry.PortJSON, "alpha"):           port,
		registry.ParticipantPortKey(registry.PortValidatorAdmin, "alpha"): port,
		"app_provider_ui": 7001,
	}
	s.Credentials = map[string]registry.Credential{"alpha": {JWT: "alpha-token"}}
	s.Topology = &registry.Topology{
		Profile:      registry.TopologyProfileCustom,
		Fingerprint:  "sha256:abc",
		Participants: []registry.Participant{{Name: "alpha", Kind: registry.ParticipantKindValidator, UIPortKey: "app_provider_ui", Synchronizers: []string{"global", "settlement"}}},
	}
	generated := filepath.Join(s.DataDir, "overlay.env")
	if err := os.WriteFile(generated, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.GeneratedFiles = RecordGeneratedFiles(s.DataDir, []string{generated})
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}

	probes := instanceProbes{
		daemon: func(context.Context) (string, error) { return "29.2.1", nil },
		services: func(context.Context, *registry.State) ([]string, error) {
			return []string{"canton", "console", "splice"}, nil
		},
		ps: func(context.Context, *registry.State) ([]containerRow, error) {
			return []containerRow{{Service: "canton", State: "running", Health: "healthy"}, {Service: "console", State: "exited"}, {Service: "splice", State: "running", Health: "healthy"}}, nil
		},
		dial: func(context.Context, string) error { return nil },
		http: srv.Client(),
		ui: func(_ context.Context, _ *registry.State, es []types.Endpoint) {
			for i := range es {
				es[i].Reachability = types.ReachabilityOK
			}
		},
	}
	old := checkProbes
	checkProbes = probes
	t.Cleanup(func() { checkProbes = old })
	return s, probes
}

func statuses(r types.CheckReport) map[string]types.CheckStatus {
	out := map[string]types.CheckStatus{}
	for _, res := range r.Results {
		out[res.ID] = res.Status
	}
	return out
}

func TestCollectCheck_AHealthyInstancePasses(t *testing.T) {
	checkLab(t, &fakeLedger{connected: []string{"settlement", "global"}})
	r, err := CollectCheck(context.Background(), "lab", CheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"host.docker", "registry.state", "containers.present", "containers.healthy", "ports.published",
		"participant.alpha.ledger", "participant.alpha.auth", "participant.alpha.synchronizers", "validator.alpha.readyz", "ui.app_provider_ui"}
	if len(r.Results) != len(want) {
		t.Fatalf("results %+v", r.Results)
	}
	for i, res := range r.Results {
		if res.ID != want[i] || res.Status != types.CheckPass {
			t.Errorf("result %d: %s %s %q %s", i, res.ID, res.Status, res.Message, res.Detail)
		}
	}
	if r.Overall != types.CheckHealthy || r.Target != (types.CheckTarget{Kind: "local", Name: "lab"}) || r.SpliceVersion != "0.10.4" || r.Fingerprint != "sha256:abc" {
		t.Fatalf("report %+v", r)
	}
	if got := r.Results[7].Message; got != "connected to global, settlement" {
		t.Fatalf("synchronizers message %q", got)
	}
}

func TestCollectCheck_ReportsWhatIsBroken(t *testing.T) {
	s, probes := checkLab(t, &fakeLedger{connected: []string{"global"}, rejectJWT: true, notReady: true})
	probes.ps = func(context.Context, *registry.State) ([]containerRow, error) {
		return []containerRow{{Service: "canton", State: "running", Health: "unhealthy"}, {Service: "console", State: "exited", ExitCode: 1}}, nil
	}
	probes.dial = func(_ context.Context, addr string) error {
		if strings.HasSuffix(addr, ":7001") {
			return errors.New("connection refused")
		}
		return nil
	}
	probes.ui = func(_ context.Context, _ *registry.State, es []types.Endpoint) {
		es[0].Reachability, es[0].ReachabilityDetail = types.ReachabilityUnreachable, "connection refused"
	}
	checkProbes = probes
	if err := os.WriteFile(filepath.Join(s.DataDir, "overlay.env"), []byte("A=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r, err := CollectCheck(context.Background(), "lab", CheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	got := statuses(r)
	for id, want := range map[string]types.CheckStatus{
		"registry.state":                  types.CheckWarn,
		"containers.present":              types.CheckFail,
		"containers.healthy":              types.CheckSkip,
		"ports.published":                 types.CheckFail,
		"participant.alpha.ledger":        types.CheckPass,
		"participant.alpha.auth":          types.CheckFail,
		"participant.alpha.synchronizers": types.CheckFail,
		"validator.alpha.readyz":          types.CheckFail,
		"ui.app_provider_ui":              types.CheckWarn,
	} {
		if got[id] != want {
			t.Errorf("%s = %s, want %s", id, got[id], want)
		}
	}
	var table bytes.Buffer
	check.WriteTable(&table, r)
	for _, want := range []string{"overlay.env: edited", "splice", "not connected to settlement", "HTTP 401", "HTTP 503", "app_provider_ui (Wallet · alpha) on 7001"} {
		if !strings.Contains(table.String(), want) {
			t.Errorf("table lacks %q:\n%s", want, table.String())
		}
	}
}

func TestCollectCheck_HealthyNamesTheFailingContainer(t *testing.T) {
	_, probes := checkLab(t, &fakeLedger{connected: []string{"global", "settlement"}})
	probes.ps = func(context.Context, *registry.State) ([]containerRow, error) {
		return []containerRow{{Service: "canton", State: "running", Health: "unhealthy"}, {Service: "console", State: "exited", ExitCode: 1}, {Service: "splice", State: "running", Health: "healthy"}}, nil
	}
	checkProbes = probes
	r, err := CollectCheck(context.Background(), "lab", CheckRequest{Only: []string{"containers"}})
	if err != nil {
		t.Fatal(err)
	}
	healthy := r.Results[1]
	if healthy.Status != types.CheckFail || healthy.Detail != "canton: waiting (running, unhealthy)\nconsole: failed (exited, exit 1)" {
		t.Fatalf("%+v", healthy)
	}
	if len(healthy.Remediation) != 1 || healthy.Remediation[0] != "canton-devkit localnet logs lab --service canton" {
		t.Fatalf("remediation %v", healthy.Remediation)
	}
}

func TestCollectCheck_AStoppedInstanceSkipsTheRest(t *testing.T) {
	s, _ := checkLab(t, &fakeLedger{})
	s.Status = registry.StatusStopped
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	r, err := CollectCheck(context.Background(), "lab", CheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Results[1].Status != types.CheckFail || r.Results[1].Remediation[0] != "canton-devkit localnet start lab" {
		t.Fatalf("registry.state %+v", r.Results[1])
	}
	for _, res := range r.Results[2:] {
		if res.Status != types.CheckSkip {
			t.Errorf("%s = %s, want skip", res.ID, res.Status)
		}
	}
}

func TestCollectCheck_AnUnreadableRecordFailsTheRecordCheck(t *testing.T) {
	checkLab(t, &fakeLedger{})
	if err := os.WriteFile(registry.PathFor("lab"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := CollectCheck(context.Background(), "lab", CheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Results) != 2 || r.Results[1].Status != types.CheckFail || !strings.Contains(r.Results[1].Detail, "parse") {
		t.Fatalf("results %+v", r.Results)
	}
	if _, err := CollectCheck(context.Background(), "nope", CheckRequest{}); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("missing instance: %v", err)
	}
}

func TestRunCheck_ExitCodes(t *testing.T) {
	_, probes := checkLab(t, &fakeLedger{connected: []string{"global", "settlement"}})
	run := func(opts CheckOptions) (int, string, string) {
		var out, errw bytes.Buffer
		code := RunCheck(context.Background(), &out, &errw, opts)
		return code, out.String(), errw.String()
	}
	if code, out, _ := run(CheckOptions{Name: "lab", Format: "json"}); code != ExitSuccess || !strings.Contains(out, `"overall": "healthy"`) {
		t.Fatalf("healthy: %d %s", code, out)
	}
	if code, _, errw := run(CheckOptions{Name: "lab", CheckRequest: CheckRequest{Only: []string{"pqs"}}}); code != ExitUserError || !strings.Contains(errw, `no check matches "pqs"`) {
		t.Fatalf("unknown id: %d %s", code, errw)
	}
	if code, _, _ := run(CheckOptions{Name: "nope"}); code != ExitUserError {
		t.Fatalf("unknown instance: %d", code)
	}

	probes.ui = func(_ context.Context, _ *registry.State, es []types.Endpoint) {
		es[0].Reachability = types.ReachabilityUnreachable
	}
	checkProbes = probes
	if code, _, _ := run(CheckOptions{Name: "lab"}); code != ExitSuccess {
		t.Fatalf("a warning alone: %d", code)
	}
	if code, _, _ := run(CheckOptions{Name: "lab", Strict: true}); code != ExitCheckFailed {
		t.Fatalf("a warning with --strict: %d", code)
	}

	probes.daemon = func(context.Context) (string, error) { return "", errors.New("Cannot connect to the Docker daemon") }
	checkProbes = probes
	if code, out, _ := run(CheckOptions{Name: "lab"}); code != ExitCheckFailed || !strings.Contains(out, "Cannot connect to the Docker daemon") {
		t.Fatalf("docker down: %d %s", code, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var out, errw bytes.Buffer
	if code := RunCheck(ctx, &out, &errw, CheckOptions{Name: "lab", Wait: time.Minute}); code != ExitTimeout || !strings.Contains(errw.String(), "1 failed, retrying until") {
		t.Fatalf("--wait: %d %s", code, errw.String())
	}
}

func TestTelemetryCheckID_DropsNames(t *testing.T) {
	for id, want := range map[string]string{
		"host.docker":                          "host.docker",
		"participant.trader-1.synchronizers":   "participant.synchronizers",
		"validator.alpha.readyz":               "validator.readyz",
		"ui.app_provider_ui":                   "ui.app_provider_ui",
		"declared.vetting.assets.alpha.global": "declared.vetting",
	} {
		if got := TelemetryCheckID(id); got != want {
			t.Errorf("TelemetryCheckID(%q) = %q, want %q", id, got, want)
		}
	}
}
