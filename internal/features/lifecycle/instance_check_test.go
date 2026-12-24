package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type fakeLedger struct {
	connected   []string
	accept      string
	rejectJWT   bool
	echoRequest bool
	notReady    bool
}

func (f *fakeLedger) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/validator/readyz" {
		if f.notReady {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	token := r.Header.Get("Authorization")
	switch {
	case f.echoRequest:
		http.Error(w, "refused "+token, http.StatusBadGateway)
		return
	case token == "", f.accept != "" && token != "Bearer "+f.accept, f.rejectJWT && r.URL.Path == "/v2/authenticated-user":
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

func fakeDaemon(context.Context) (docker.CheckResult, string) {
	return docker.CheckResult{Status: docker.StatusOK}, "29.2.1"
}

func noDaemon(context.Context) (docker.CheckResult, string) {
	return docker.CheckResult{Status: docker.StatusFail, Detail: "Cannot connect to the Docker daemon", Remediation: "Start Docker Desktop\nor Colima"}, ""
}

func labContainers(health ...ContainerHealth) func(context.Context, string) ([]ContainerHealth, error) {
	return func(context.Context, string) ([]ContainerHealth, error) { return slices.Clone(health), nil }
}

var (
	readyCanton  = ContainerHealth{Service: "canton", State: "running", Health: "healthy"}
	readySplice  = ContainerHealth{Service: "splice", State: "running", Health: "healthy"}
	doneConsole  = ContainerHealth{Service: "console", State: "exited"}
	failedCanton = ContainerHealth{Service: "canton", State: "running", Health: "unhealthy"}
	exitedCanton = ContainerHealth{Service: "canton", State: "exited", ExitCode: 137}
	pausedCanton = ContainerHealth{Service: "canton", State: "paused"}
	bootingNode  = ContainerHealth{Service: "canton", State: "running", Health: "starting"}
)

func installCheckProbes(t *testing.T, l *fakeLedger) {
	t.Helper()
	srv := httptest.NewServer(l)
	t.Cleanup(srv.Close)
	address := srv.Listener.Addr().String()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	old := checkProbes
	t.Cleanup(func() { checkProbes = old })
	checkProbes = instanceProbes{
		daemon: fakeDaemon,
		services: func(context.Context, *registry.State) ([]string, error) {
			return []string{"canton", "console", "splice"}, nil
		},
		containers:  labContainers(readyCanton, doneConsole, readySplice),
		spliceReady: func(context.Context, string) bool { return false },
		dial:        func(context.Context, string) error { return nil },
		page:        func(context.Context, string, string) (int, error) { return http.StatusOK, nil },
		http:        &http.Client{Transport: transport},
	}
	stubPublishedPorts(t, func(string, int) (int, bool) { return 0, false })
}

func checkLab(t *testing.T, l *fakeLedger) *registry.State {
	t.Helper()
	isolateWithoutDocker(t)
	l.accept = "alpha-token"
	installCheckProbes(t, l)

	s := registry.NewState("lab", "0.10.4")
	s.Status = registry.StatusRunning
	s.DataDir = registry.DataDirFor("lab")
	s.Ports = map[string]int{
		registry.ParticipantPortKey(registry.PortJSON, "alpha"):           17575,
		registry.ParticipantPortKey(registry.PortValidatorAdmin, "alpha"): 17503,
		"app_provider_ui": 7001,
	}
	s.Credentials = map[string]registry.Credential{"alpha": {JWT: "alpha-token"}}
	s.Topology = &registry.Topology{
		Profile:      registry.TopologyProfileCustom,
		Fingerprint:  "sha256:abc",
		Participants: []registry.Participant{{Name: "alpha", Kind: registry.ParticipantKindValidator, UIPortKey: "app_provider_ui", Synchronizers: []string{"global", "settlement"}}},
	}
	generated := filepath.Join(s.DataDir, "overlay.env")
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(generated, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.GeneratedFiles = recordGeneratedFiles(s.DataDir, []string{generated})
	writeState(t, s)
	return s
}

func writeState(t *testing.T, s *registry.State) {
	t.Helper()
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func collectCheck(t *testing.T, name string, only ...string) types.CheckReport {
	t.Helper()
	r, err := CollectCheck(context.Background(), name, check.Request{Only: only})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func resultOf(t *testing.T, r types.CheckReport, id string) types.CheckResult {
	t.Helper()
	i := slices.IndexFunc(r.Results, func(res types.CheckResult) bool { return res.ID == id })
	if i < 0 {
		t.Fatalf("the report has no %s: %+v", id, r.Results)
	}
	return r.Results[i]
}

func requireResult(t *testing.T, r types.CheckReport, id string, status types.CheckStatus, message string, steps ...string) {
	t.Helper()
	res := resultOf(t, r, id)
	if res.Status != status || !strings.Contains(res.Message+"\n"+res.Detail, message) || !slices.Equal(res.Remediation, steps) {
		t.Errorf("%s = %s %q\n%s\nremediation %q\nwant %s %q\nremediation %q", id, res.Status, res.Message, res.Detail, res.Remediation, status, message, steps)
	}
	requireCommandsParse(t, res.Remediation)
}

func requireCommandsParse(t *testing.T, steps []string) {
	t.Helper()
	for _, step := range steps {
		line, ok := strings.CutPrefix(step, "canton-devkit localnet ")
		if !ok {
			continue
		}
		words := strings.Fields(line)
		if slices.Contains([]string{"check", "restore", "doctor", "dar", "config"}, words[0]) {
			continue
		}
		found := false
		for _, c := range Feature().Commands {
			cmd := c.New(feature.CLI{})
			if cmd.Name() != words[0] {
				continue
			}
			found = true
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			if err := cmd.ParseFlags(words[1:]); err != nil {
				t.Errorf("%q: %v", step, err)
				continue
			}
			if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
				t.Errorf("%q: %v", step, err)
			}
		}
		if !found {
			t.Errorf("%q names no command", step)
		}
	}
}

func TestCollectCheck_AHealthyInstancePasses(t *testing.T) {
	checkLab(t, &fakeLedger{connected: []string{"settlement", "global"}})
	r := collectCheck(t, "lab")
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
	s := checkLab(t, &fakeLedger{connected: []string{"global"}, rejectJWT: true, notReady: true})
	checkProbes.containers = labContainers(failedCanton, ContainerHealth{Service: "console", State: "exited", ExitCode: 1})
	checkProbes.dial = func(_ context.Context, addr string) error {
		if strings.HasSuffix(addr, ":7001") {
			return errors.New("connection refused")
		}
		return nil
	}
	checkProbes.page = func(context.Context, string, string) (int, error) { return 0, errors.New("connection refused") }
	if err := os.WriteFile(filepath.Join(s.DataDir, "overlay.env"), []byte("A=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := collectCheck(t, "lab")
	downUp := []string{"canton-devkit localnet down lab", "canton-devkit localnet up lab"}
	cantonLogs := []string{"canton-devkit localnet logs lab --service canton", "canton-devkit localnet restart lab"}
	requireResult(t, r, "registry.state", types.CheckWarn, "overlay.env: edited", downUp...)
	requireResult(t, r, "containers.present", types.CheckFail, "splice", downUp...)
	requireResult(t, r, "containers.healthy", types.CheckSkip, "")
	requireResult(t, r, "ports.published", types.CheckFail, "app_provider_ui (Wallet · alpha) on 7001: connection refused", "canton-devkit localnet restart lab")
	requireResult(t, r, "participant.alpha.ledger", types.CheckPass, "3.7.5")
	requireResult(t, r, "participant.alpha.auth", types.CheckFail, "HTTP 401", downUp...)
	requireResult(t, r, "participant.alpha.synchronizers", types.CheckFail, "not connected to settlement", cantonLogs...)
	requireResult(t, r, "validator.alpha.readyz", types.CheckFail, "HTTP 503", "canton-devkit localnet logs lab --service splice", "canton-devkit localnet restart lab")
	requireResult(t, r, "ui.app_provider_ui", types.CheckWarn, "connection refused", "canton-devkit localnet logs lab --service nginx", "canton-devkit localnet restart lab")
}

func TestCollectCheck_HealthyNamesTheFailingContainer(t *testing.T) {
	checkLab(t, &fakeLedger{connected: []string{"global", "settlement"}})
	for name, tt := range map[string]struct {
		health  []ContainerHealth
		message string
		steps   []string
	}{
		"broken": {
			[]ContainerHealth{failedCanton, {Service: "console", State: "exited", ExitCode: 1}, readySplice},
			"canton: waiting (running, unhealthy)\nconsole: failed (exited, exit 1)",
			[]string{"canton-devkit localnet logs lab --service canton", "canton-devkit localnet restart lab"},
		},
		"starting": {
			[]ContainerHealth{bootingNode, doneConsole, readySplice},
			"1 of 3 containers are still starting",
			[]string{"canton-devkit localnet check lab --wait 10m"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			checkProbes.containers = labContainers(tt.health...)
			requireResult(t, collectCheck(t, "lab", "containers"), "containers.healthy", types.CheckFail, tt.message, tt.steps...)
		})
	}
	checkProbes.containers = labContainers()
	requireResult(t, collectCheck(t, "lab", "containers.healthy"), "containers.healthy", types.CheckFail, "the instance has no containers", "canton-devkit localnet up lab")
}

func TestCollectCheck_AsksSpliceWhileDockerStillSaysStarting(t *testing.T) {
	checkLab(t, &fakeLedger{connected: []string{"global", "settlement"}})
	bootingSplice := ContainerHealth{Name: "lab-splice", Service: "splice", State: "running", Health: "starting"}
	for name, tt := range map[string]struct {
		canton  ContainerHealth
		ready   bool
		status  types.CheckStatus
		message string
	}{
		"splice answers":                        {readyCanton, true, types.CheckPass, "3 containers ready or completed"},
		"splice does not answer":                {readyCanton, false, types.CheckFail, "1 of 3 containers are still starting\nsplice: "},
		"splice answers, canton still starting": {bootingNode, true, types.CheckFail, "1 of 3 containers are still starting\ncanton: "},
	} {
		t.Run(name, func(t *testing.T) {
			checkProbes.containers = labContainers(tt.canton, doneConsole, bootingSplice)
			checkProbes.spliceReady = func(_ context.Context, container string) bool { return container == "lab-splice" && tt.ready }
			var steps []string
			if tt.status == types.CheckFail {
				steps = []string{"canton-devkit localnet check lab --wait 10m"}
			}
			requireResult(t, collectCheck(t, "lab", "containers"), "containers.healthy", tt.status, tt.message, steps...)
		})
	}
}

func TestCollectCheck_RefreshesPortsThatDockerMoved(t *testing.T) {
	s := checkLab(t, &fakeLedger{connected: []string{"global", "settlement"}})
	jsonKey, validatorKey := registry.ParticipantPortKey(registry.PortJSON, "alpha"), registry.ParticipantPortKey(registry.PortValidatorAdmin, "alpha")
	s.Topology.Participants[0].InternalPorts = map[string]int{registry.PortJSON: 7575, registry.PortValidatorAdmin: 5003}
	s.Topology.Digest, s.Topology.Applied = "sha256:abc", "sha256:abc"
	s.Ports[PortCantonMetrics] = 17013
	s.ComposeProject = "canton-lab"
	writeState(t, s)
	refresh := "canton-devkit localnet refresh --name lab"
	host := map[string]int{"canton:7575": 17575, "splice:5003": 17503, "canton:10013": 17013}
	published := func(service string, internal int) (int, bool) {
		port, ok := host[service+":"+strconv.Itoa(internal)]
		return port, ok
	}
	stubPublishedPorts(t, published)
	r := collectCheck(t, "lab", "ports", "participant", "validator")
	for _, id := range []string{"ports.published", "participant.alpha.ledger", "validator.alpha.readyz"} {
		requireResult(t, r, id, types.CheckPass, "")
	}

	host["canton:7575"], host["splice:5003"], host["canton:10013"] = 33001, 33002, 33003
	r = collectCheck(t, "lab", "ports", "participant", "validator")
	requireResult(t, r, "ports.published", types.CheckFail, "3 of 4 recorded ports are not the ones that Docker publishes\n"+
		PortCantonMetrics+": the record says 17013, Docker publishes 33003\n"+
		jsonKey+": the record says 17575, Docker publishes 33001\n"+
		validatorKey+": the record says 17503, Docker publishes 33002", refresh)
	requireResult(t, r, "participant.alpha.ledger", types.CheckFail, "the JSON Ledger API does not answer\n"+jsonKey+": the record says 17575", refresh)
	requireResult(t, r, "participant.alpha.auth", types.CheckSkip, "")
	requireResult(t, r, "validator.alpha.readyz", types.CheckFail, "the validator app is not ready\n"+validatorKey+": the record says 17503", refresh)

	resetCantonPortsCache()
	t.Cleanup(resetCantonPortsCache)
	prev := reconcileContainersList
	t.Cleanup(func() { reconcileContainersList = prev })
	reconcileContainersList = labContainers(healthyCoreContainers()...)
	if _, _, changed := ReconcileOne(context.Background(), "lab"); !changed {
		t.Fatal("refresh changed nothing")
	}
	got := readState(t, "lab").Ports
	if got[jsonKey] != 33001 || got[validatorKey] != 33002 || got[PortCantonMetrics] != 33003 || got["app_provider_ui"] != 7001 {
		t.Fatalf("ports after refresh = %v", got)
	}
	r = collectCheck(t, "lab", "ports", "participant", "validator")
	for _, id := range []string{"ports.published", "participant.alpha.ledger", "validator.alpha.readyz"} {
		requireResult(t, r, id, types.CheckPass, "")
	}
}

func TestCollectCheck_APortThatWasNotCapturedNamesTheWayToIt(t *testing.T) {
	s := checkLab(t, &fakeLedger{connected: []string{"global", "settlement"}})
	delete(s.Ports, registry.ParticipantPortKey(registry.PortJSON, "alpha"))
	s.Topology.Participants[0].InternalPorts = map[string]int{registry.PortJSON: 7575}
	writeState(t, s)
	const lost = "the port of the JSON Ledger API was not captured"
	requireResult(t, collectCheck(t, "lab", "participant"), "participant.alpha.ledger", types.CheckFail, lost, "canton-devkit localnet restart lab")
	stubPublishedPorts(t, func(string, int) (int, bool) { return 33001, true })
	requireResult(t, collectCheck(t, "lab", "participant"), "participant.alpha.ledger", types.CheckFail, lost, "canton-devkit localnet refresh --name lab")
}

func TestCollectCheck_AWalletThatAnswersWithAnErrorWarns(t *testing.T) {
	s := checkLab(t, &fakeLedger{})
	logsRestart := []string{"canton-devkit localnet logs lab --service nginx", "canton-devkit localnet restart lab"}
	answer := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(answer) }))
	defer srv.Close()
	checkProbes.page = uiPageStatus
	s.Ports["app_provider_ui"] = srv.Listener.Addr().(*net.TCPAddr).Port
	writeState(t, s)
	for status, want := range map[int]types.CheckStatus{
		http.StatusOK: types.CheckPass, http.StatusFound: types.CheckPass, http.StatusNotFound: types.CheckPass,
		http.StatusInternalServerError: types.CheckWarn, http.StatusBadGateway: types.CheckWarn,
	} {
		answer = status
		r := collectCheck(t, "lab", "ui")
		if want == types.CheckPass {
			requireResult(t, r, "ui.app_provider_ui", want, " answers")
			continue
		}
		requireResult(t, r, "ui.app_provider_ui", want, " answers with an error\nHTTP "+strconv.Itoa(status), logsRestart...)
	}

	overlay := filepath.Join(s.DataDir, "loopback-ports.yaml")
	if err := os.WriteFile(overlay, []byte("- \"127.0.0.1:32771:2000\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkProbes.page = func(context.Context, string, string) (int, error) { return 0, io.EOF }
	requireResult(t, collectCheck(t, "lab", "ui"), "ui.app_provider_ui", types.CheckWarn, "(empty reply); stale loopback-ports.yaml",
		"canton-devkit localnet down lab", "canton-devkit localnet up lab")
}

func TestCollectCheck_AWalletCheckExistsBeforeItsPort(t *testing.T) {
	s := checkLab(t, &fakeLedger{})
	s.Status, s.Ports = registry.StatusFailed, map[string]int{}
	writeState(t, s)
	checkProbes.containers = labContainers()
	r, err := CollectCheck(context.Background(), "lab", check.Request{Skip: []string{"ui"}})
	if err != nil {
		t.Fatal(err)
	}
	requireResult(t, r, "registry.state", types.CheckFail, "the instance is failed", "canton-devkit localnet up lab")
	requireResult(t, collectCheck(t, "lab"), "ui.app_provider_ui", types.CheckSkip, "")

	s.Status = registry.StatusRunning
	writeState(t, s)
	checkProbes.containers = labContainers(readyCanton)
	requireResult(t, collectCheck(t, "lab", "ui"), "ui.app_provider_ui", types.CheckWarn, "the port of the wallet was not captured",
		"canton-devkit localnet down lab", "canton-devkit localnet up lab")
}

func TestCollectCheck_ReportsWhyDockerCannotBeUsed(t *testing.T) {
	checkLab(t, &fakeLedger{})
	checkProbes.daemon = noDaemon
	r := collectCheck(t, "lab", "host", "containers")
	requireResult(t, r, "host.docker", types.CheckFail, "Cannot connect to the Docker daemon", "Start Docker Desktop", "or Colima", "canton-devkit localnet doctor")
	requireResult(t, r, "containers.present", types.CheckSkip, "")

	checkProbes.daemon = fakeDaemon
	checkProbes.containers = func(context.Context, string) ([]ContainerHealth, error) {
		return nil, errors.New("docker compose ps: exit status 1")
	}
	requireResult(t, collectCheck(t, "lab", "containers"), "containers.present", types.CheckFail, "exit status 1", "canton-devkit localnet doctor")
	checkProbes.services = func(context.Context, *registry.State) ([]string, error) {
		return nil, errors.New("no such file: compose.yaml")
	}
	requireResult(t, collectCheck(t, "lab", "containers"), "containers.present", types.CheckFail, "no such file: compose.yaml", "canton-devkit localnet down lab", "canton-devkit localnet up lab")
}

func TestCollectCheck_NeverPrintsAToken(t *testing.T) {
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJhbHBoYSJ9.c2lnbmF0dXJl"
	for _, token := range []string{"alpha-token", jwt} {
		s := checkLab(t, &fakeLedger{echoRequest: true})
		s.Credentials["alpha"] = registry.Credential{JWT: token}
		writeState(t, s)
		r := collectCheck(t, "lab", "participant")
		requireResult(t, r, "participant.alpha.ledger", types.CheckFail, "HTTP 502: refused Bearer [redacted", "canton-devkit localnet logs lab --service canton", "canton-devkit localnet restart lab")
		for _, format := range check.Formats() {
			var out bytes.Buffer
			if err := check.Write(&out, format, r, check.Output{Title: "lab"}); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), token) {
				t.Errorf("the %s report prints the token:\n%s", format, out.String())
			}
		}
	}
}

func TestCollectCheck_AStoppedInstanceSkipsTheRest(t *testing.T) {
	s := checkLab(t, &fakeLedger{})
	s.Status = registry.StatusStopped
	writeState(t, s)
	checkProbes.containers = labContainers(exitedCanton, doneConsole)
	r := collectCheck(t, "lab")
	requireResult(t, r, "registry.state", types.CheckFail, "the instance is stopped", "canton-devkit localnet start lab")
	for _, res := range r.Results[2:] {
		if res.Status != types.CheckSkip {
			t.Errorf("%s = %s, want skip", res.ID, res.Status)
		}
	}
	requireResult(t, collectCheck(t, "lab", "containers.healthy"), "containers.healthy", types.CheckFail, "canton: failed (exited, exit 137)", "canton-devkit localnet start lab")
}

func TestCollectCheck_AnUnknownInstanceOrCheckIsAnError(t *testing.T) {
	checkLab(t, &fakeLedger{})
	if _, err := CollectCheck(context.Background(), "nope", check.Request{}); !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("missing instance: %v", err)
	}
	var unknown *check.UnknownSelectorError
	if _, err := CollectCheck(context.Background(), "lab", check.Request{Only: []string{"pqs"}}); !errors.As(err, &unknown) {
		t.Errorf("unknown check: %v", err)
	}
}
