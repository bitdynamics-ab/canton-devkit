package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

const bankConfig = `version: 1
name: lab
spliceVersion: 0.11.0
dedicatedSynchronizers: {settlement: {}}
validators:
  - {name: bank, synchronizers: [{name: settlement}]}
  - {name: exchange, synchronizers: [{name: settlement}]}
`

func configInput(yaml string) *localnetconfig.Input {
	return &localnetconfig.Input{YAML: []byte(yaml), Source: "/lab/localnet.yaml"}
}

type configUp struct {
	composeFiles []string
	envFiles     []string
	started      bool
	composeRunnerStub
}

func (u *configUp) Up(context.Context) error {
	s, err := registry.Read("lab")
	u.started = err == nil && s.Topology.ConfigStarted
	u.upCalls++
	return nil
}

func upWithConfig(t *testing.T, yaml string, change func(*UpOptions)) (*configUp, int, string) {
	t.Helper()
	return upWithConfigContext(context.Background(), t, yaml, change)
}

func upWithConfigContext(ctx context.Context, t *testing.T, yaml string, change func(*UpOptions)) (*configUp, int, string) {
	t.Helper()
	projectDir := fakeSpliceProject(t)
	u := &configUp{}
	opts := &UpOptions{
		Name:          "lab",
		SkipPreflight: true,
		FetchFn: func(context.Context, splice.Version, string, io.Writer) (string, error) {
			return projectDir, nil
		},
		NewRunner: func(_ string, composeFiles, envFiles, _ []string, _ string, _ io.Writer) composeOps {
			u.composeFiles, u.envFiles = composeFiles, envFiles
			return u
		},
	}
	if yaml != "" {
		opts.Config = configInput(yaml)
	}
	if change != nil {
		change(opts)
	}
	var out bytes.Buffer
	code := RunUp(ctx, &progress.TextProgress{OutW: &out, ErrW: &out}, opts)
	return u, code, out.String()
}

func mustUp(t *testing.T, yaml string) *configUp {
	t.Helper()
	u, code, out := upWithConfig(t, yaml, nil)
	if code != exitcode.ExitSuccess {
		t.Fatalf("up = %d\n%s", code, out)
	}
	return u
}

func readLab(t *testing.T) *registry.State {
	t.Helper()
	s, err := registry.Read("lab")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func markDown(t *testing.T) {
	t.Helper()
	if err := MarkStatus(readLab(t), registry.StatusStopped); err != nil {
		t.Fatal(err)
	}
}

func newRegistry(t *testing.T) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv(localnetconfig.DamlPackageEnv, "")
}

func TestUpWithConfig_StartsWhatTheFileDeclares(t *testing.T) {
	newRegistry(t)
	u := mustUp(t, bankConfig)
	s := readLab(t)

	overlay := filepath.Join(registry.DataDirFor("lab"), "localnetconfig", "compose.localnet.yaml")
	if u.composeFiles[len(u.composeFiles)-1] != overlay || !slices.Equal(s.ComposeFiles, u.composeFiles) {
		t.Errorf("compose files = %v, want %s last", u.composeFiles, overlay)
	}
	if !slices.Equal(s.Profiles, []string{"sv", "swagger-ui", "multi-sync"}) {
		t.Errorf("profiles = %v", s.Profiles)
	}
	env, err := os.ReadFile(u.envFiles[len(u.envFiles)-1])
	if err != nil || !strings.Contains(string(env), "APP_PROVIDER_PROFILE=off") || !strings.Contains(string(env), "APP_USER_PROFILE=off") {
		t.Errorf("overlay env = %s, %v", env, err)
	}
	if !u.started {
		t.Error("the instance was not recorded as started before its containers")
	}
	top := s.Topology
	if top.Profile != "custom" || top.DefaultParticipant != "bank" || !slices.Equal(top.ParticipantNames(), []string{"sv", "bank", "exchange"}) || top.ConfigSource != "/lab/localnet.yaml" {
		t.Errorf("topology = %+v", top)
	}
	if len(top.Synchronizers) != 2 || top.Synchronizers[1].Alias != "settlement" || top.Synchronizers[1].Kind != registry.SynchronizerKindDedicated {
		t.Errorf("synchronizers = %+v", top.Synchronizers)
	}
	if s.Credentials["bank"].JWT == "" || top.Participants[1].Auth.JWT == "" {
		t.Error("bank has no ledger token")
	}
}

func TestUpWithConfig_LaterRunsUseTheSavedCopy(t *testing.T) {
	newRegistry(t)
	mustUp(t, bankConfig)
	before := readLab(t).Topology
	markDown(t)
	mustUp(t, "")
	after := readLab(t).Topology
	if after.ConfigDigest != before.ConfigDigest || after.ConfigSource != before.ConfigSource || !slices.Equal(after.ParticipantNames(), before.ParticipantNames()) {
		t.Errorf("topology after a plain up = %+v, want %+v", after, before)
	}

	markDown(t)
	if err := os.Remove(filepath.Join(registry.DataDirFor("lab"), "localnetconfig", "localnet.yaml")); err != nil {
		t.Fatal(err)
	}
	if u, code, out := upWithConfig(t, "", nil); code != exitcode.ExitUserError || u.upCalls != 0 || !strings.Contains(out, "pass the file again with --file") {
		t.Errorf("up without the saved copy = %d\n%s", code, out)
	}
}

func TestUpWithConfig_ChangesToAStartedInstance(t *testing.T) {
	for name, tc := range map[string]struct {
		old, new string
		refused  string
	}{
		"adds a party":        {"{name: bank,", "{name: bank, parties: [{hint: alice}],", ""},
		"adds a validator":    {"validators:\n", "validators:\n  - {name: newbie}\n", "adds validator newbie"},
		"removes a validator": {"  - {name: exchange, synchronizers: [{name: settlement}]}\n", "", "removes validator exchange"},
		"adds a synchronizer": {"{settlement: {}}", "{settlement: {}, repo: {}}", "adds synchronizer repo"},
		"changes a priority":  {"{name: exchange, synchronizers: [{name: settlement}]}", "{name: exchange, synchronizers: [{name: settlement, priority: 3}]}", "changes a connection priority"},
		"moves the ports":     {"name: lab\n", "name: lab\nbasePort: 21000\n", "moves the published ports"},
		"changes the version": {"0.11.0", "0.10.6", "changes the Splice version"},
	} {
		t.Run(name, func(t *testing.T) {
			newRegistry(t)
			mustUp(t, bankConfig)
			markDown(t)
			digest := readLab(t).Topology.ConfigDigest
			u, code, out := upWithConfig(t, strings.Replace(bankConfig, tc.old, tc.new, 1), nil)
			if tc.refused == "" {
				if code != exitcode.ExitSuccess || !strings.Contains(out, "LocalNet config: 1 created.") {
					t.Errorf("up = %d\n%s", code, out)
				}
				return
			}
			if code != exitcode.ExitUserError || u.upCalls != 0 || !strings.Contains(out, tc.refused) || !strings.Contains(out, "deletes its ledger data") {
				t.Errorf("up = %d\n%s", code, out)
			}
			if got := readLab(t); got.Topology.ConfigDigest != digest || got.Status != registry.StatusStopped {
				t.Errorf("a refused file changed the instance: %+v", got)
			}
		})
	}
}

func basePortWithBusyLedgerOfBank(t *testing.T) (basePort, ledger int) {
	t.Helper()
	for base := 12000; base < 30000; base += 200 {
		if _, err := DeriveUIPorts(uiports.EnvVars(), base); err != nil {
			continue
		}
		ledger := base + 101
		taken, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", ledger))
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = taken.Close() })
		return base, ledger
	}
	t.Fatal("no free block of ports")
	return 0, 0
}

func TestUpWithConfig_TheFileCanChangeUntilContainersStart(t *testing.T) {
	newRegistry(t)
	basePort, port := basePortWithBusyLedgerOfBank(t)
	busy := strings.Replace(bankConfig, "name: lab\n", fmt.Sprintf("name: lab\nbasePort: %d\n", basePort), 1)
	u, code, out := upWithConfig(t, busy, nil)
	if code != exitcode.ExitPreflightFail || u.upCalls != 0 || !strings.Contains(out, fmt.Sprintf("bank ledger=%d", port)) || !strings.Contains(out, "basePort in the file") {
		t.Fatalf("up on a busy port = %d\n%s", code, out)
	}
	if readLab(t).Topology.ConfigStarted {
		t.Fatal("recorded as started without starting a container")
	}
	stubProjectContainers(t)
	mustUp(t, bankConfig)
}

func TestUpWithConfig_OnAnInstanceWithoutAFile(t *testing.T) {
	newRegistry(t)
	if _, code, out := upWithConfig(t, "", func(o *UpOptions) { o.Version = "0.10.6" }); code != exitcode.ExitSuccess {
		t.Fatalf("plain up = %d\n%s", code, out)
	}
	markDown(t)
	if _, code, out := upWithConfig(t, bankConfig, nil); code != exitcode.ExitUserError || !strings.Contains(out, "run up without --file") {
		t.Errorf("another LocalNet = %d\n%s", code, out)
	}
	mustUp(t, "version: 1\nvalidators: [{name: app-provider}, {name: app-user}]\n")
	if s := readLab(t); !localnetconfig.FromFile(s) || s.SpliceVersion != "0.10.6" {
		t.Errorf("state = %s %+v", s.SpliceVersion, s.Topology)
	}
}

func TestUpWithConfig_AnInstanceKeepsItsVersionWhenTheFileNamesNone(t *testing.T) {
	newRegistry(t)
	const unpinned = "version: 1\nvalidators: [{name: bank}]\n"
	if _, code, out := upWithConfig(t, unpinned, func(o *UpOptions) { o.Version = "0.10.6" }); code != exitcode.ExitSuccess {
		t.Fatalf("first up = %d\n%s", code, out)
	}
	if newest, _ := localnetconfig.DefaultSpliceVersion(); newest == "0.10.6" {
		t.Fatal("the default must differ from the instance's version")
	}
	markDown(t)
	mustUp(t, unpinned)
	if s := readLab(t); s.SpliceVersion != "0.10.6" {
		t.Errorf("version = %s", s.SpliceVersion)
	}
}

func TestUpWithConfig_AFirstUpThatFailedEarlyKeepsItsVersion(t *testing.T) {
	newRegistry(t)
	basePort, _ := basePortWithBusyLedgerOfBank(t)
	const unpinned = "version: 1\nvalidators: [{name: bank}]\n"
	busy := fmt.Sprintf("%sbasePort: %d\n", unpinned, basePort)
	if _, code, out := upWithConfig(t, busy, func(o *UpOptions) { o.Version = "0.10.6" }); code != exitcode.ExitPreflightFail {
		t.Fatalf("first up = %d\n%s", code, out)
	}
	if s := readLab(t); s.Topology.ConfigStarted || s.SpliceVersion != "0.10.6" {
		t.Fatalf("state = %s %+v", s.SpliceVersion, s.Topology)
	}
	if _, code, out := upWithConfig(t, "", nil); code != exitcode.ExitPreflightFail || !strings.Contains(out, "(Splice 0.10.6, kept from the previous up") {
		t.Errorf("up without the file = %d\n%s", code, out)
	}
	stubProjectContainers(t)
	if _, code, out := upWithConfig(t, unpinned, nil); code != exitcode.ExitSuccess || !strings.Contains(out, "(Splice 0.10.6, kept from the previous up") {
		t.Errorf("up with a corrected file = %d\n%s", code, out)
	}
	if s := readLab(t); s.SpliceVersion != "0.10.6" {
		t.Errorf("version = %s", s.SpliceVersion)
	}
}

func TestUpWithConfig_AnotherVersionBeforeContainersStartedReusesNothing(t *testing.T) {
	newRegistry(t)
	basePort, _ := basePortWithBusyLedgerOfBank(t)
	busy := strings.Replace(bankConfig, "name: lab\n", fmt.Sprintf("name: lab\nbasePort: %d\n", basePort), 1)
	if _, code, out := upWithConfig(t, strings.Replace(busy, "0.11.0", "0.10.6", 1), nil); code != exitcode.ExitPreflightFail {
		t.Fatalf("first up = %d\n%s", code, out)
	}
	stubProjectContainers(t)
	if _, code, out := upWithConfig(t, bankConfig, nil); code != exitcode.ExitSuccess || strings.Contains(out, "was created with Splice") {
		t.Errorf("up with another version = %d\n%s", code, out)
	}
	if s := readLab(t); s.SpliceVersion != "0.11.0" {
		t.Errorf("version = %s", s.SpliceVersion)
	}
}

func TestUpWithConfig_Refuses(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml   string
		change func(*UpOptions)
		want   string
	}{
		"an invalid file": {"version: 1\nvalidators: [{name: utils}]\n", nil, "/lab/localnet.yaml:2:15: validators[0].name: \"utils\" is reserved"},
		"broken YAML":     {"version: [", nil, "/lab/localnet.yaml:"},
		"a remote block":  {bankConfig + "remote: {host: vps.example.com, user: ops}\n", nil, "not on vps.example.com; remove the remote block"},
		"a port base":     {bankConfig, func(o *UpOptions) { o.PortBase = 21000 }, "cannot be combined with --port-base"},
		"another version": {bankConfig, func(o *UpOptions) { o.Version = "0.10.6" }, "sets spliceVersion 0.11.0, but Splice 0.10.6 was requested"},
	} {
		t.Run(name, func(t *testing.T) {
			newRegistry(t)
			u, code, out := upWithConfig(t, tc.yaml, tc.change)
			if code != exitcode.ExitUserError || u.upCalls != 0 || !strings.Contains(out, tc.want) {
				t.Errorf("up = %d, want %q\n%s", code, tc.want, out)
			}
			if _, err := registry.Read("lab"); err == nil {
				t.Error("a refused file registered an instance")
			}
		})
	}
}

func TestSameConfig(t *testing.T) {
	with := func(digest string) *registry.State {
		return &registry.State{Topology: &registry.Topology{ConfigDigest: digest}}
	}
	for name, tc := range map[string]struct {
		a, b *registry.State
		want bool
	}{
		"both new":          {nil, nil, true},
		"appeared":          {nil, with("a"), false},
		"removed":           {with("a"), nil, false},
		"same file":         {with("a"), with("a"), true},
		"other file":        {with("a"), with("b"), false},
		"plain stays plain": {&registry.State{}, &registry.State{}, true},
	} {
		if got := sameConfig(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: sameConfig = %v", name, got)
		}
	}
}

func TestLiveStatus_NeedsProofOfTheSynchronizerBootstrap(t *testing.T) {
	running := []ContainerHealth{
		{Service: "canton", State: "running", Health: "healthy"}, {Service: "postgres", State: "running", Health: "healthy"},
		{Service: "nginx", State: "running"}, {Service: "splice", State: "running", Health: "healthy"},
	}
	done := append(slices.Clone(running), ContainerHealth{Service: "multi-sync-startup", State: "exited", OneShot: true})
	failed := append(slices.Clone(running), ContainerHealth{Service: "multi-sync-startup", State: "exited", ExitCode: 1, OneShot: true})
	for name, tc := range map[string]struct {
		status     registry.Status
		profiles   []string
		containers []ContainerHealth
		want       registry.Status
	}{
		"bootstrapped":                      {registry.StatusFailed, []string{"multi-sync"}, done, registry.StatusRunning},
		"bootstrap failed":                  {registry.StatusFailed, []string{"multi-sync"}, failed, registry.StatusPartial},
		"bootstrap never ran":               {registry.StatusFailed, []string{"multi-sync"}, running, registry.StatusPartial},
		"running, its container was pruned": {registry.StatusRunning, []string{"multi-sync"}, running, registry.StatusRunning},
		"no dedicated synchronizer":         {registry.StatusFailed, []string{"sv"}, running, registry.StatusRunning},
	} {
		s := &registry.State{Status: tc.status, Profiles: tc.profiles, SpliceVersion: "0.11.0"}
		if got := liveStatus(s, tc.containers); got != tc.want {
			t.Errorf("%s: status = %s, want %s", name, got, tc.want)
		}
	}
}

func TestStartAndRestart_AfterAnUnfinishedUp(t *testing.T) {
	for status, wantUp := range map[registry.Status]bool{
		registry.StatusCreating: true, registry.StatusFailed: true, registry.StatusStopped: false, registry.StatusPartial: false,
	} {
		t.Run(string(status), func(t *testing.T) {
			newRegistry(t)
			mustUp(t, bankConfig)
			if err := MarkStatus(readLab(t), status); err != nil {
				t.Fatal(err)
			}
			ran := false
			var out, errw bytes.Buffer
			RunStart(context.Background(), progress.NopProgress{}, &out, &errw, &StartOptions{
				Name: "lab",
				runUp: func(_ context.Context, _ progress.Progress, opts *UpOptions) int {
					ran = opts.Version == "0.11.0"
					return exitcode.ExitSuccess
				},
				listContainers: func(context.Context, string) ([]containers.Info, error) {
					return []containers.Info{{Service: "canton", State: "exited"}}, nil
				},
				NewRunner: func(string, string, io.Writer) composeStarter { return &startStub{} },
			})
			if ran != wantUp {
				t.Errorf("start ran up: %v, want %v\n%s%s", ran, wantUp, out.String(), errw.String())
			}
		})
	}
}

type startStub struct{}

func (*startStub) Start(context.Context) error          { return nil }
func (*startStub) WaitForHealthy(context.Context) error { return nil }

func TestLoopbackPorts_FollowTheHostPortsOfTheFile(t *testing.T) {
	path, err := WriteLoopbackPortsOverlay(t.TempDir(), []registry.Participant{{
		Name:          "bank",
		InternalPorts: map[string]int{registry.PortLedger: 20101, registry.PortAdmin: 20102, registry.PortValidatorAdmin: 20103},
		HostPorts:     map[string]int{registry.PortLedger: 21101, registry.PortValidatorAdmin: 21103},
	}}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{`"127.0.0.1:21101:20101"`, `"127.0.0.1:0:20102"`, `"127.0.0.1:21103:20103"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("no %s in\n%s", want, data)
		}
	}
}

func TestCreate_FromAConfig(t *testing.T) {
	newRegistry(t)
	jobsReset()
	base := t.TempDir()
	got := make(chan *UpOptions, 1)
	prevUp, prevPreflight := runUp, runPreflightForVersion
	t.Cleanup(func() { runUp, runPreflightForVersion = prevUp, prevPreflight })
	runUp = func(_ context.Context, _ progress.Progress, opts *UpOptions) int {
		got <- opts
		return exitcode.ExitSuccess
	}
	var needs types.LocalNetConfigMemory
	var version string
	runPreflightForVersion = func(_ context.Context, v splice.Version, m types.LocalNetConfigMemory) types.PreflightReport {
		version, needs = v.Tag, m
		return types.PreflightReport{OK: true}
	}
	hub := stream.New()
	defer hub.Close()
	post := func(req types.CreateInstanceRequest) (int, string) {
		body, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		handleCreate(hub, nil)(rec, httptest.NewRequest(http.MethodPost, "/api/instances", bytes.NewReader(body)))
		return rec.Code, rec.Body.String()
	}

	for name, tc := range map[string]struct {
		req  types.CreateInstanceRequest
		want string
	}{
		"invalid file":      {types.CreateInstanceRequest{Name: "x", ConfigYAML: "version: 1\nvalidators: [{name: utils}]\n"}, "reserved for the Canton console"},
		"relative base dir": {types.CreateInstanceRequest{ConfigYAML: bankConfig, ConfigBaseDir: "lab"}, "config_base_dir must be an absolute path"},
		"port base":         {types.CreateInstanceRequest{ConfigYAML: bankConfig, PortBase: 21000}, "cannot be combined"},
	} {
		if code, body := post(tc.req); code != http.StatusBadRequest || !strings.Contains(body, tc.want) {
			t.Errorf("%s = %d %s", name, code, body)
		}
	}

	code, body := post(types.CreateInstanceRequest{ConfigYAML: bankConfig, ConfigBaseDir: base})
	if code != http.StatusAccepted || !strings.Contains(body, `"instance": "lab"`) {
		t.Fatalf("create = %d %s", code, body)
	}
	opts := <-got
	if opts.Name != "lab" || string(opts.Config.YAML) != bankConfig || !slices.Equal(opts.Config.Dirs, []string{base}) {
		t.Errorf("options = %+v, config %+v", opts, opts.Config)
	}
	if version != "0.11.0" || needs.GeneratedValidators != 2 || needs.MinBytes <= needs.BaseMinBytes {
		t.Errorf("preflight checked %s with %+v", version, needs)
	}
}

func TestUpCommand_NameComesFromTheFileUnlessGiven(t *testing.T) {
	for _, tc := range []struct {
		args []string
		yaml string
		want string
	}{
		{nil, bankConfig, "lab"},
		{[]string{"other"}, bankConfig, "other"},
		{[]string{"--name", "flagged"}, bankConfig, "flagged"},
		{nil, "version: 1\n", ""},
	} {
		cmd := UpCommand(nil)
		if err := cmd.ParseFlags(tc.args); err != nil {
			t.Fatal(err)
		}
		got, err := upName(cmd, cmd.Flags().Args(), configInput(tc.yaml))
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%v: name = %q, %v", tc.args, got, err)
		}
	}
}
