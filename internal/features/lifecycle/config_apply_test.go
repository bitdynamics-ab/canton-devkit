package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile/darfiletest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network/networktest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var aliceConfig = strings.Replace(bankConfig, "{name: bank,", "{name: bank, parties: [{hint: alice}],", 1)

func labNetwork(t *testing.T) networktest.Network {
	t.Helper()
	net := networktest.Network{
		"sv":       networktest.New("sv", "global"),
		"bank":     networktest.New("bank", "global", "settlement"),
		"exchange": networktest.New("exchange", "global", "settlement"),
	}
	prev := openConfigNetwork
	t.Cleanup(func() { openConfigNetwork = prev })
	openConfigNetwork = func(*registry.State) configNetwork { return net }
	return net
}

func TestUpWithConfig_AFailedApplyIsFinishedByTheNextStart(t *testing.T) {
	newRegistry(t)
	net := labNetwork(t)
	net["bank"].Fail["AllocateParty"] = []error{errors.New("no space")}
	u, code, out := upWithConfig(t, aliceConfig, nil)
	if code != exitcode.ExitRuntimeFailure || u.upCalls != 1 || !strings.Contains(out, "party alice on bank: allocate it on global: no space") || !strings.Contains(out, "localnet up lab` again") {
		t.Fatalf("up = %d\n%s", code, out)
	}
	s := readLab(t)
	if s.Status != registry.StatusFailed || !s.Topology.ConfigPending {
		t.Errorf("status = %s, pending = %v", s.Status, s.Topology.ConfigPending)
	}
	healthy := []ContainerHealth{
		{Service: "canton", State: "running", Health: "healthy"}, {Service: "postgres", State: "running", Health: "healthy"},
		{Service: "nginx", State: "running"}, {Service: "splice", State: "running", Health: "healthy"},
		{Service: multiSyncStartup, State: "exited", OneShot: true},
	}
	if got := liveStatus(s, healthy); got != registry.StatusPartial {
		t.Errorf("healthy containers turn it into %s", got)
	}
	s.Status = registry.StatusStopped
	if !lastUpUnfinished(s) {
		t.Error("a stopped instance forgets that its config was not applied")
	}

	if err := MarkStatus(readLab(t), registry.StatusPartial); err != nil {
		t.Fatal(err)
	}
	stubProjectContainers(t)
	var started bytes.Buffer
	RunStart(context.Background(), progress.NopProgress{}, &started, &started, &StartOptions{
		Name: "lab",
		runUp: func(_ context.Context, _ progress.Progress, opts *UpOptions) int {
			_, code, out = upWithConfig(t, "", func(o *UpOptions) { o.Version = opts.Version })
			return code
		},
		listContainers: func(context.Context, string) ([]containers.Info, error) {
			return []containers.Info{{Service: "canton", State: "running"}}, nil
		},
	})
	if code != exitcode.ExitSuccess || !strings.Contains(out, "LocalNet config: 1 created.") {
		t.Fatalf("the next start = %d\n%s%s", code, started.String(), out)
	}
	if s := readLab(t); s.Status != registry.StatusRunning || s.Topology.ConfigPending || liveStatus(s, healthy) != registry.StatusRunning {
		t.Errorf("status = %s, pending = %v", s.Status, s.Topology.ConfigPending)
	}
}

func TestUpWithConfig_BadPackagesStopBeforeAnyContainer(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"broken.dar": "not a DAR", filepath.Join("app", "daml.yaml"): "name: app\nversion: 1.0.0\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prev := buildPackages
	t.Cleanup(func() { buildPackages = prev })
	buildPackages = func(context.Context, string, bool) error { return errors.New("Main.daml:3: parse error") }
	inDir := func(o *UpOptions) { o.Config.Dirs = []string{dir} }

	for pkg, want := range map[string]string{"dar: broken.dar": "broken.dar", "project: app": "Main.daml:3: parse error"} {
		newRegistry(t)
		u, code, out := upWithConfig(t, bankConfig+"packages:\n  - {"+pkg+", uploadTo: [bank]}\n", inDir)
		if code != exitcode.ExitUserError || u.upCalls != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: up = %d\n%s", pkg, code, out)
		}
	}

	newRegistry(t)
	net := labNetwork(t)
	mainID, depID := darfiletest.Write(t, filepath.Join(dir, "assets.dar"))
	net["bank"].PackagesOf = func([]byte) []string { return []string{mainID, depID} }
	if _, code, out := upWithConfig(t, bankConfig+"packages:\n  - {dar: assets.dar, uploadTo: [bank]}\n", inDir); code != exitcode.ExitSuccess || !net["bank"].Packages[mainID] {
		t.Errorf("up with a DAR = %d\n%s", code, out)
	}
}

func TestUpWithConfig_ARunningInstanceIsRefusedBeforeItsPackagesAreBuilt(t *testing.T) {
	newRegistry(t)
	mustUp(t, bankConfig)
	stubProjectContainers(t, "canton")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "daml.yaml"), []byte("name: app\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := buildPackages
	t.Cleanup(func() { buildPackages = prev })
	buildPackages = func(context.Context, string, bool) error {
		t.Error("built the packages of a running instance")
		return nil
	}
	_, code, out := upWithConfig(t, bankConfig+"packages:\n  - {project: "+dir+", uploadTo: [bank]}\n", func(o *UpOptions) { o.Config.Dirs = []string{dir} })
	if code != exitcode.ExitUserError || !strings.Contains(out, "already running") {
		t.Errorf("up = %d\n%s", code, out)
	}
}

func TestUpWithConfig_AnInterruptedApplyStaysPending(t *testing.T) {
	newRegistry(t)
	net := labNetwork(t)
	ctx, cancel := context.WithCancel(context.Background())
	net["bank"].Fail["AllocateParty"] = []error{context.Canceled}
	openConfigNetwork = func(*registry.State) configNetwork {
		cancel()
		return net
	}
	_, code, out := upWithConfigContext(ctx, t, aliceConfig, nil)
	if code != exitcode.ExitTimeout || !strings.Contains(out, "Interrupted while creating") {
		t.Errorf("up = %d\n%s", code, out)
	}
	if s := readLab(t); s.Status != registry.StatusFailed || !s.Topology.ConfigPending {
		t.Errorf("status = %s, pending = %v", s.Status, s.Topology.ConfigPending)
	}
}

func TestUpWithConfig_EndsWithTheCheck(t *testing.T) {
	newRegistry(t)
	net := labNetwork(t)
	delete(net["exchange"].Synchronizers, "settlement")
	_, code, out := upWithConfig(t, bankConfig, nil)
	if code != exitcode.ExitCheckFailed || !strings.Contains(out, "connection settlement on exchange: not connected") || !strings.Contains(out, "localnet config verify lab") {
		t.Errorf("up = %d\n%s", code, out)
	}
	if s := readLab(t); s.Status != registry.StatusRunning {
		t.Errorf("status = %s", s.Status)
	}
}

func TestUpWithConfig_WarningsOfTheCheckDoNotFailIt(t *testing.T) {
	newRegistry(t)
	net := labNetwork(t)
	net["bank"].Users["ops"] = &networktest.User{Primary: "other::bank"}
	_, code, out := upWithConfig(t, strings.Replace(bankConfig, "{name: bank,", "{name: bank, users: [{id: ops}],", 1), nil)
	if code != exitcode.ExitSuccess || !strings.Contains(out, "warning: user ops on bank: its primary party is other::bank") || !strings.Contains(out, "1 warning, 0 failed") {
		t.Errorf("up = %d\n%s", code, out)
	}
}

func TestUpWithConfig_AnInterruptedCheckKeepsTheInstanceRunning(t *testing.T) {
	newRegistry(t)
	net := labNetwork(t)
	ctx, cancel := context.WithCancel(context.Background())
	openConfigNetwork = func(*registry.State) configNetwork {
		cancel()
		return net
	}
	_, code, out := upWithConfigContext(ctx, t, bankConfig, nil)
	if code != exitcode.ExitTimeout || !strings.Contains(out, "Interrupted while checking") {
		t.Errorf("up = %d\n%s", code, out)
	}
	if s := readLab(t); s.Status != registry.StatusRunning {
		t.Errorf("status = %s", s.Status)
	}
}

func TestUpWithConfig_ChecksThePackagesItUploaded(t *testing.T) {
	newRegistry(t)
	net := labNetwork(t)
	dir := t.TempDir()
	dar := filepath.Join(dir, "assets.dar")
	mainID, depID := darfiletest.Write(t, dar)
	net["bank"].PackagesOf = func([]byte) []string {
		if err := os.WriteFile(dar, []byte("half of a new build"), 0o644); err != nil {
			t.Error(err)
		}
		return []string{mainID, depID}
	}
	_, code, out := upWithConfig(t, bankConfig+"packages:\n  - {dar: assets.dar, uploadTo: [bank]}\n", func(o *UpOptions) { o.Config.Dirs = []string{dir} })
	if code != exitcode.ExitSuccess {
		t.Errorf("up = %d\n%s", code, out)
	}
}
