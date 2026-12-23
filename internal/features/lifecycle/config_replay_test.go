package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/render"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func markStopped(t *testing.T, name string) {
	t.Helper()
	if err := MarkStatus(readState(t, name), registry.StatusStopped); err != nil {
		t.Fatal(err)
	}
}

func (u *configUp) start(name string, live bool) (int, *upRecorder, string) {
	u.t.Helper()
	return u.startAnd(false, name, live)
}

func (u *configUp) startAnd(verify bool, name string, live bool) (int, *upRecorder, string) {
	u.t.Helper()
	rec := &upRecorder{}
	var out, errw bytes.Buffer
	code := RunStart(context.Background(), rec, &out, &errw, &StartOptions{
		Name:   name,
		Verify: verify,
		listContainers: func(context.Context, string) ([]containers.Info, error) {
			if !live {
				return nil, nil
			}
			return []containers.Info{{Service: "canton", State: "exited"}}, nil
		},
		NewRunner: fakeStarter(starterFn{
			start: func(context.Context) error { return nil },
			wait:  func(context.Context) error { return nil },
		}),
		runUp: func(_ context.Context, prog progress.Progress, o *UpOptions) int { return u.run(prog, o) },
	})
	return code, rec, out.String() + errw.String()
}

func requireReplayed(t *testing.T, u *configUp, name string, before *registry.State) {
	t.Helper()
	after := readState(t, name)
	if after.Status != registry.StatusRunning || after.Topology.Digest != before.Topology.Digest || after.Topology.Source != "/lab/localnet.yaml" {
		t.Errorf("state after the replay: %s %+v", after.Status, after.Topology)
	}
	if !slices.Contains(u.composeFiles, filepath.Join(configDir(name), render.ComposeFile)) {
		t.Errorf("the replay dropped the overlay of the config: %v", u.composeFiles)
	}
}

func TestRunStart_ReplaysTheConfigWhenTheContainersWereRemoved(t *testing.T) {
	u := newConfigUp(t)
	before := u.mustUp("lab", labConfig)
	markStopped(t, "lab")

	code, rec, out := u.start("lab", false)
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunStart = %d at %s: %s %s", code, rec.failed, rec.cause, out)
	}
	if rec.finished[progress.StepLoadConfig] == "" || rec.finished[progress.StepPlan] == "" {
		t.Fatalf("steps %v: start must replay the saved config", rec.started)
	}
	if slices.Contains(rec.started, progress.StepVerify) {
		t.Error("start verified without --verify")
	}
	requireReplayed(t, u, "lab", before)
}

func TestRunUp_FindsTheSavedFilesOfAMovedRegistry(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	markStopped(t, "lab")
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(registry.Root(), moved); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CANTON_DEVKIT_REGISTRY", moved)

	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab"}); code != exitcode.ExitSuccess {
		t.Fatalf("up = %d at %s: %s", code, rec.failed, rec.cause)
	}
	if s := readState(t, "lab"); s.DataDir != filepath.Join(moved, "lab") {
		t.Errorf("data dir = %s", s.DataDir)
	}
}

func TestRecreate_ReplaysTheConfig(t *testing.T) {
	u := newConfigUp(t)
	before := u.mustUp("lab", labConfig)
	prev := runUp
	t.Cleanup(func() { runUp = prev })
	rec := &upRecorder{}
	runUp = func(_ context.Context, _ progress.Progress, opts *UpOptions) int { return u.run(rec, opts) }
	hub := stream.New()
	defer hub.Close()
	markStopped(t, "lab")

	realRecreateWork(context.Background(), hub, "lab", before.SpliceVersion)

	if rec.failed != "" || rec.finished[progress.StepLoadConfig] == "" {
		t.Fatalf("recreate failed at %s: %s; steps %v", rec.failed, rec.cause, rec.started)
	}
	requireReplayed(t, u, "lab", before)
}

func TestConfigInstance_StartAndRestartRecordTheValidatorPorts(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	want := nodeNamed(savedPlanFor(t, "lab"), "alpha").Ports.ValidatorAdmin
	published := func(offset int) {
		stubPublishedPorts(t, func(_ string, internal int) (int, bool) { return internal + offset, true })
	}
	port := func() int { return readState(t, "lab").Ports["validator_admin_alpha"] }

	published(21000)
	markStopped(t, "lab")
	if code, _, out := u.start("lab", true); code != exitcode.ExitSuccess || port() != want+21000 {
		t.Errorf("start = %d, validator port %d, want %d: %s", code, port(), want+21000, out)
	}

	published(22000)
	var out, errw bytes.Buffer
	if code := RunRestart(context.Background(), &out, &errw, &RestartOptions{Name: "lab", NewRunner: okRestarter(nil, nil)}); code != exitcode.ExitSuccess || port() != want+22000 {
		t.Errorf("restart = %d, validator port %d, want %d: %s", code, port(), want+22000, errw.String())
	}
}

func TestRunUp_KeepsPartyAndTokenAliasesOfAConfigInstance(t *testing.T) {
	u := newConfigUp(t)
	st := u.mustUp("aliases", labConfig)
	st.Parties = map[string]registry.PartyRef{"bob": {Alias: "bob", PartyID: "bob::1220ab", Role: "alpha"}}
	st.Tokens = map[string]registry.TokenRef{"GOLD": {Symbol: "GOLD", InstrumentID: "GOLD", IssuerParty: "bob::1220ab"}}
	st.Status = registry.StatusStopped
	if err := registry.Write(st); err != nil {
		t.Fatal(err)
	}
	kept := u.mustUp("aliases", labConfig)
	if kept.Parties["bob"].PartyID != "bob::1220ab" || kept.Tokens["GOLD"].IssuerParty != "bob::1220ab" {
		t.Fatalf("aliases after up: parties %v, tokens %v", kept.Parties, kept.Tokens)
	}
}

func TestRestoreState_KeepsTheConfigOfTheInstance(t *testing.T) {
	seedStoppedInstance(t, "demo")
	own := readState(t, "demo")
	own.Topology = &registry.Topology{Source: "/own/localnet.yaml", Dirs: []string{"/own"}, Digest: "sha256:plan", Applied: "sha256:plan"}
	if err := registry.Write(own); err != nil {
		t.Fatal(err)
	}
	if err := RestoreState("demo", func() (*registry.State, error) {
		restored := registry.NewState("demo", "0.6.4")
		restored.DataDir = "/elsewhere/demo"
		restored.Topology = &registry.Topology{Source: "/elsewhere/localnet.yaml", Digest: "sha256:plan"}
		return restored, nil
	}); err != nil {
		t.Fatal(err)
	}
	restored := readState(t, "demo")
	if restored.DataDir != own.DataDir {
		t.Errorf("data dir after the restore = %s, want %s", restored.DataDir, own.DataDir)
	}
	if got := restored.Topology; got.Source != "/own/localnet.yaml" || got.Applied != "sha256:plan" || !slices.Equal(got.Dirs, []string{"/own"}) {
		t.Errorf("topology after the restore = %+v", got)
	}
}

func TestUpCommand_EachFlagAppliesItsOwnChanges(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", labConfig)
	calls := recordProjectCalls(t)
	prev := runDockerPreflight
	t.Cleanup(func() { runDockerPreflight = prev })
	reached := false
	runDockerPreflight = func(context.Context, docker.Options) *docker.Report {
		reached = true
		return &docker.Report{Results: []docker.CheckResult{{Status: docker.StatusFail}}}
	}
	file := filepath.Join(t.TempDir(), "localnet.yaml")
	for _, tc := range []struct {
		yaml, flag, want string
		code             int
	}{
		{grownLab, "", "only with --apply-restart, which keeps the ledger data", exitcode.ExitUserError},
		{grownLab, "--apply-restart", "Preflight failed", exitcode.ExitPreflightFail},
		{shrunkLab, "--apply-restart", "only with --recreate, which deletes the ledger data", exitcode.ExitUserError},
		{shrunkLab, "--recreate", "Preflight failed", exitcode.ExitPreflightFail},
	} {
		if err := os.WriteFile(file, []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{"lab", "--file", file}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		reached = false
		cmd := UpCommand(Feature().Profiles)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		var code exitcode.ExitCodeError
		if err := cmd.Execute(); !errors.As(err, &code) || int(code) != tc.code || !strings.Contains(out.String(), tc.want) || reached != (tc.code == exitcode.ExitPreflightFail) {
			t.Errorf("up %q = %v, reached Docker %v, want %d and %q:\n%s", tc.flag, err, reached, tc.code, tc.want, out.String())
		}
	}
	if s := readState(t, "lab"); s.Status != registry.StatusRunning || calls.stopped != nil || calls.removed != nil {
		t.Errorf("status %s, stopped %v, removed %v", s.Status, calls.stopped, calls.removed)
	}
}

func TestUpCommand_FileFlag(t *testing.T) {
	if f := UpCommand(Feature().Profiles).Flag("file"); f == nil || f.Shorthand != "f" {
		t.Fatalf("file flag = %+v", f)
	}
	isolateWithoutDocker(t)
	file := filepath.Join(t.TempDir(), "localnet.yaml")
	if err := os.WriteFile(file, []byte("name: lab\n"+labConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--file", file, "--port-base", "20000"}, "drop the port base"},
		{[]string{"--file", file, "--version", "0.10.4"}, "the LocalNet config sets spliceVersion 0.10.2"},
		{[]string{"--file", filepath.Join(filepath.Dir(file), "missing.yaml")}, "read the LocalNet config"},
		{[]string{"--file", ""}, "read the LocalNet config"},
		{[]string{"--file", "default"}, "or set name in the LocalNet config"},
	} {
		cmd := UpCommand(Feature().Profiles)
		var errw bytes.Buffer
		cmd.SetOut(io.Discard)
		cmd.SetErr(&errw)
		cmd.SetArgs(tc.args)
		var code exitcode.ExitCodeError
		if err := cmd.Execute(); !errors.As(err, &code) || int(code) != exitcode.ExitUserError || !strings.Contains(errw.String(), tc.want) {
			t.Errorf("%q: %v, stderr %q, want %q", tc.args, err, errw.String(), tc.want)
		}
		requireNoRecord(t, "lab")
	}
}
