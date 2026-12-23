package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	upLab     = "canton-devkit localnet up lab"
	downLab   = "canton-devkit localnet down lab"
	removeLab = "canton-devkit localnet remove lab"
	waitLab   = "canton-devkit localnet check lab --wait 10m"
)

func TestCheckRecord_NamesTheCommandForEveryState(t *testing.T) {
	health := map[string][]ContainerHealth{
		"none":   nil,
		"exited": {exitedCanton, doneConsole},
		"paused": {pausedCanton, doneConsole},
		"broken": {failedCanton, doneConsole},
		"ready":  healthyCoreContainers(),
	}
	cantonLogs := "canton-devkit localnet logs lab --service canton"
	for _, tt := range []struct {
		name       string
		change     func(*registry.State)
		containers string
		status     types.CheckStatus
		message    string
		steps      []string
	}{
		{"stopped", func(s *registry.State) { s.Status = registry.StatusStopped }, "exited", types.CheckFail, "the instance is stopped", []string{"canton-devkit localnet start lab"}},
		{"stopped without containers", func(s *registry.State) { s.Status = registry.StatusStopped }, "none", types.CheckFail, "the instance is stopped", []string{"canton-devkit localnet start lab"}},
		{"stopped in the record only", func(s *registry.State) { s.Status = registry.StatusStopped }, "ready", types.CheckWarn, "the record says stopped, but the containers run", []string{"canton-devkit localnet refresh --name lab"}},
		{"paused", func(s *registry.State) { s.Status = registry.StatusPaused }, "paused", types.CheckFail, "the instance is paused", []string{"canton-devkit localnet resume lab"}},
		{"paused in the record only", func(s *registry.State) { s.Status = registry.StatusPaused }, "exited", types.CheckFail, "none of its containers is", []string{cantonLogs, "canton-devkit localnet restart lab"}},
		{"paused without containers", func(s *registry.State) { s.Status = registry.StatusPaused }, "none", types.CheckFail, "it has no containers", []string{upLab}},
		{"failed", func(s *registry.State) { s.Status = registry.StatusFailed }, "broken", types.CheckFail, "the instance is failed", []string{cantonLogs, upLab}},
		{"failed before it had containers", func(s *registry.State) { s.Status = registry.StatusFailed }, "none", types.CheckFail, "the instance is failed", []string{upLab}},
		{"interrupted up", func(s *registry.State) { s.Status = registry.StatusCreating }, "ready", types.CheckFail, "the instance is creating", []string{upLab}},
		{"partial", func(s *registry.State) { s.Status = registry.StatusPartial }, "broken", types.CheckFail, "the instance is partial", []string{cantonLogs, upLab}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := checkLab(t, &fakeLedger{})
			tt.change(s)
			writeState(t, s)
			checkProbes.containers = labContainers(health[tt.containers]...)
			requireResult(t, collectCheck(t, "lab"), "registry.state", tt.status, tt.message, tt.steps...)
		})
	}
}

func TestCheckRecord_WaitsForTheOperationThatHoldsTheLock(t *testing.T) {
	s := checkLab(t, &fakeLedger{})
	s.Status = registry.StatusCreating
	writeState(t, s)
	checkProbes.containers = labContainers(bootingNode)
	release, err := registry.Lock("lab")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r := collectCheck(t, "lab", "registry", "containers.present")
	requireResult(t, r, "registry.state", types.CheckFail, "another operation on the instance is not finished (status creating)", waitLab)
	requireResult(t, collectCheck(t, "lab", "containers.present"), "containers.present", types.CheckFail, "2 of 3 services have no container", waitLab)

	s.Status = registry.StatusRunning
	writeState(t, s)
	requireResult(t, collectCheck(t, "lab"), "registry.state", types.CheckPass, "running, schema 2")
}

func TestCheckRecord_ParallelChecksDoNotTakeEachOtherForAnOperation(t *testing.T) {
	s := checkLab(t, &fakeLedger{})
	s.Status = registry.StatusStopped
	writeState(t, s)
	checkProbes.containers = labContainers(exitedCanton, doneConsole)

	stop := make(chan struct{})
	var checks sync.WaitGroup
	for range 4 {
		checks.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				r, err := CollectCheck(context.Background(), "lab", check.Request{Only: []string{checkRecord}})
				if err != nil {
					t.Error(err)
					return
				}
				if res := r.Results[0]; res.Message != "the instance is stopped" || !slices.Equal(res.Remediation, []string{"canton-devkit localnet start lab"}) {
					t.Errorf("registry.state = %q, remediation %q", res.Message, res.Remediation)
					return
				}
			}
		})
	}
	for i := range 200 {
		release, err := registry.Lock("lab")
		if err != nil {
			t.Errorf("lock %d is refused while only checks run: %v", i, err)
			break
		}
		release()
		time.Sleep(time.Millisecond)
	}
	close(stop)
	checks.Wait()
}

func TestCheckRecord_AnUnreadableRecordNamesTheWayBack(t *testing.T) {
	checkLab(t, &fakeLedger{})
	path := registry.PathFor("lab")
	aside := "mv " + path + " " + path + ".broken"
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := collectCheck(t, "lab")
	if len(r.Results) != 2 {
		t.Fatalf("results %+v", r.Results)
	}
	requireResult(t, r, "registry.state", types.CheckFail, "parse "+path, aside, upLab+" --version 0.10.4")
	if got := collectCheck(t, "lab", "participant"); len(got.Results) != 2 {
		t.Errorf("--only participant hides the unreadable record: %+v", got.Results)
	}
	if got, err := CollectCheck(context.Background(), "lab", check.Request{Skip: []string{"host", "registry"}}); err != nil || len(got.Results) != 2 {
		t.Errorf("--skip host,registry hides the unreadable record: %v %+v", err, got.Results)
	}
	if got := collectCheck(t, "lab", "host"); len(got.Results) != 1 {
		t.Errorf("--only host = %+v", got.Results)
	}

	if err := os.WriteFile(path, []byte(`{"schema_version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	requireResult(t, collectCheck(t, "lab"), "registry.state", types.CheckFail, "schema_version 99", "upgrade canton-devkit to the release that wrote the record, or a later one")
}

func checkConfigInstance(t *testing.T, config string, health ...ContainerHealth) *configUp {
	t.Helper()
	u := newConfigUp(t)
	u.mustUp("lab", config)
	installCheckProbes(t, &fakeLedger{connected: []string{"global"}})
	checkProbes.containers = labContainers(health...)
	return u
}

func TestCollectCheck_AnInstanceFromAFilePasses(t *testing.T) {
	checkConfigInstance(t, labConfig, readyCanton, readySplice, doneConsole)
	s := readState(t, "lab")
	s.Ports["validator_admin_alpha"] = 25503
	writeState(t, s)
	r := collectCheck(t, "lab")
	for _, res := range r.Results {
		if res.Status == types.CheckFail && !strings.HasPrefix(res.ID, "validator.") {
			t.Errorf("%s failed: %s\n%s", res.ID, res.Message, res.Detail)
		}
	}
	requireResult(t, r, "registry.config", types.CheckPass, "the config and its plan are saved")
	requireResult(t, r, "validator.alpha.readyz", types.CheckPass, "ready")
	requireResult(t, r, "validator.beta.readyz", types.CheckFail, "the port of the validator app was not captured", "canton-devkit localnet restart lab")
	if want := readState(t, "lab").Topology.Fingerprint; r.Fingerprint != want || want == "" {
		t.Errorf("fingerprint %q, want %q", r.Fingerprint, want)
	}
}

func TestCollectCheck_AnUnfinishedFirstUpNeedsAnotherUp(t *testing.T) {
	u := newFailedConfigUp(t, "lab")
	installCheckProbes(t, &fakeLedger{connected: []string{"global"}})
	checkProbes.containers = labContainers(failedCanton)
	r := collectCheck(t, "lab")
	requireResult(t, r, "registry.state", types.CheckFail, notUpWithConfig("lab"), "canton-devkit localnet logs lab --service canton", upLab)
	requireResult(t, r, "registry.config", types.CheckSkip, "no up has finished with the config yet")

	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab"}); code != exitcode.ExitSuccess {
		t.Fatalf("the remedy failed at %s: %s", rec.failed, rec.cause)
	}
	checkProbes.containers = labContainers(readyCanton, readySplice, doneConsole)
	r = collectCheck(t, "lab", "registry")
	requireResult(t, r, "registry.state", types.CheckPass, "running")
	requireResult(t, r, "registry.config", types.CheckPass, "")
}

func TestCollectCheck_ALostPlanNeedsANewInstance(t *testing.T) {
	saved := func() string { return filepath.Join(configDir("lab"), localnetconfig.InputFile) }
	plan := func() string { return filepath.Join(configDir("lab"), localnetconfig.PlanFile) }
	create := "canton-devkit localnet up lab --file lab.localnet.yaml"

	u := checkConfigInstance(t, labConfig, readyCanton, readySplice, doneConsole)
	if err := os.Remove(plan()); err != nil {
		t.Fatal(err)
	}
	r := collectCheck(t, "lab", "registry", "containers")
	requireResult(t, r, "registry.state", types.CheckPass, "running")
	requireResult(t, r, "registry.config", types.CheckFail, "its saved plan is missing", "cp "+saved()+" lab.localnet.yaml", downLab, removeLab, create)

	checkProbes.containers = labContainers()
	requireResult(t, collectCheck(t, "lab", "containers"), "containers.present", types.CheckFail, "3 of 3", "cp "+saved()+" lab.localnet.yaml", downLab, removeLab, create)
	markStopped(t, "lab")
	requireResult(t, collectCheck(t, "lab"), "registry.state", types.CheckFail, "the instance is stopped", "cp "+saved()+" lab.localnet.yaml", removeLab, create)
	if code := u.run(&upRecorder{}, &UpOptions{Name: "lab"}); code != exitcode.ExitUserError {
		t.Errorf("up without its plan = %d; the check may name up instead of remove", code)
	}

	checkProbes.containers = labContainers(exitedCanton, doneConsole)
	requireResult(t, collectCheck(t, "lab"), "registry.state", types.CheckFail, "the instance is stopped", "canton-devkit localnet start lab")
	if code, rec, out := u.start("lab", true); code != exitcode.ExitSuccess {
		t.Errorf("start without the plan = %d at %s: %s", code, rec.failed, out)
	}
	s := readState(t, "lab")
	s.Status = registry.StatusFailed
	writeState(t, s)
	requireResult(t, collectCheck(t, "lab"), "registry.state", types.CheckFail, "the instance is failed", "canton-devkit localnet logs lab --service canton", "canton-devkit localnet restart lab")
	var out, errw bytes.Buffer
	if code := RunRestart(context.Background(), &out, &errw, &RestartOptions{Name: "lab", NewRunner: okRestarter(nil, nil)}); code != exitcode.ExitSuccess {
		t.Errorf("restart without the plan = %d: %s", code, errw.String())
	}

	if err := os.WriteFile(plan(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, "use the DevKit version that saved it", "cp "+saved()+" lab.localnet.yaml", downLab, removeLab, create)
}

func TestCollectCheck_TheStepsForALostPlanMakeTheInstanceAgain(t *testing.T) {
	u := checkConfigInstance(t, labConfig)
	folder := t.TempDir()
	s := readState(t, "lab")
	s.Topology.Dirs = []string{folder}
	writeState(t, s)
	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.PlanFile)); err != nil {
		t.Fatal(err)
	}
	saved, file := filepath.Join(configDir("lab"), localnetconfig.InputFile), filepath.Join(folder, "lab.localnet.yaml")
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, "its saved plan is missing",
		"cp "+saved+" "+file, downLab, removeLab, upLab+" --file "+file)

	config, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, config, 0o600); err != nil {
		t.Fatal(err)
	}
	remove := func() (int, string) {
		var out bytes.Buffer
		return RunRemove(context.Background(), &out, &out, &RemoveOptions{Name: "lab", NewRunner: nilDowner(), ConfirmStop: confirmStopPrompt(strings.NewReader(""), &out)}), out.String()
	}
	if code, out := remove(); code != exitcode.ExitUserError {
		t.Fatalf("remove without down = %d; the check may leave down out: %s", code, out)
	}
	var out bytes.Buffer
	if code := RunDown(context.Background(), &out, &out, &DownOptions{Name: "lab", NewRunner: nilDowner()}); code != exitcode.ExitSuccess {
		t.Fatalf("down = %d: %s", code, out.String())
	}
	if code, out := remove(); code != exitcode.ExitSuccess {
		t.Fatalf("remove after down = %d: %s", code, out)
	}
	in, err := localnetconfig.ReadInput(file)
	if err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Config: in}); code != exitcode.ExitSuccess {
		t.Fatalf("up failed at %s: %s", rec.failed, rec.cause)
	}
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckPass, "")

	s = readState(t, "lab")
	s.Topology.Source = "/lab/localnet.yaml"
	writeState(t, s)
	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.PlanFile)); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(folder, "lab.saved.localnet.yaml")
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, "its saved plan is missing",
		"cp "+saved+" "+other, downLab, removeLab, upLab+" --file "+other)
}

func TestCollectCheck_AMovedPackageFolderNeedsTheFile(t *testing.T) {
	u := checkConfigInstance(t, labConfig, readyCanton, readySplice, doneConsole)
	app := filepath.Join(t.TempDir(), "app")
	source, deps := filepath.Join(app, "localnet.yaml"), filepath.Join(app, "deps")
	if err := os.MkdirAll(deps, 0o755); err != nil {
		t.Fatal(err)
	}
	config := labConfig + "packages:\n  - dar: deps/a.dar\n"
	for path, content := range map[string]string{source: config, filepath.Join(deps, "a.dar"): "", filepath.Join(configDir("lab"), localnetconfig.InputFile): config} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := readState(t, "lab")
	s.Topology.Source, s.Topology.Dirs = source, []string{app}
	writeState(t, s)
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckPass, "the config and its plan are saved")

	if err := os.Rename(deps, deps+"-old"); err != nil {
		t.Fatal(err)
	}
	const missing = "packages[0].dar: deps/a.dar not found"
	withFile := upLab + " --file <file>"
	r := collectCheck(t, "lab")
	requireResult(t, r, "registry.state", types.CheckPass, "running")
	requireResult(t, r, "registry.config", types.CheckFail, missing, downLab, withFile)

	markStopped(t, "lab")
	checkProbes.containers = labContainers(exitedCanton, doneConsole)
	requireResult(t, collectCheck(t, "lab"), "registry.state", types.CheckFail, "the instance is stopped", "canton-devkit localnet start lab")
	if code, rec, out := u.start("lab", true); code != exitcode.ExitSuccess {
		t.Errorf("start with containers = %d at %s: %s", code, rec.failed, out)
	}

	markStopped(t, "lab")
	checkProbes.containers = labContainers()
	r = collectCheck(t, "lab")
	requireResult(t, r, "registry.state", types.CheckFail, "the instance is stopped", withFile)
	requireResult(t, r, "registry.config", types.CheckFail, missing, withFile)
	if code, rec, _ := u.start("lab", false); code != exitcode.ExitUserError || !strings.Contains(rec.cause, missing) {
		t.Errorf("start without containers = %d: %s; the check may name start", code, rec.cause)
	}

	corrected := filepath.Join(app, "corrected.yaml")
	if err := os.WriteFile(corrected, []byte(labConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := localnetconfig.ReadInput(corrected)
	if err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Config: in}); code != exitcode.ExitSuccess {
		t.Fatalf("up with a corrected file failed at %s: %s", rec.failed, rec.cause)
	}
	requireResult(t, collectCheck(t, "lab", "registry"), "registry.config", types.CheckPass, "")
}

func TestCollectCheck_AProvisionedPackageOutlivesItsFolder(t *testing.T) {
	u := checkConfigInstance(t, labConfig, readyCanton, readySplice, doneConsole)
	dir, file := packagedLabDir(t)
	markStopped(t, "lab")
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Config: readFileInput(t, file)}); code != exitcode.ExitSuccess {
		t.Fatalf("up failed at %s: %s", rec.failed, rec.cause)
	}
	moveAway(t, dir)
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckPass, "")
}

func TestCollectCheck_AnEditedConfigCopyNeedsTheFile(t *testing.T) {
	u := checkConfigInstance(t, labConfig, readyCanton, readySplice, doneConsole)
	saved := filepath.Join(configDir("lab"), localnetconfig.InputFile)
	if err := os.WriteFile(saved, []byte(labConfig+"  - name: gamma\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const why = "up does not apply these changes to an instance that exists"
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, why, downLab, upLab+" --file <file>")
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab"}); code != exitcode.ExitUserError || !strings.Contains(rec.cause, why) {
		t.Errorf("up = %d: %s", code, rec.cause)
	}

	source := filepath.Join(t.TempDir(), "localnet.yaml")
	if err := os.WriteFile(source, []byte(labConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readState(t, "lab")
	s.Topology.Source = source
	writeState(t, s)
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, why, downLab, upLab+" --file "+source)
}

func TestCollectCheck_ALostCopyOfABuiltinConfigNamesIt(t *testing.T) {
	u := newConfigUp(t)
	in, err := localnetconfig.ReadInput(registry.TopologyProfileDefault)
	if err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Config: in}); code != exitcode.ExitSuccess {
		t.Fatalf("up failed at %s: %s", rec.failed, rec.cause)
	}
	installCheckProbes(t, &fakeLedger{connected: []string{"global"}})
	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.InputFile)); err != nil {
		t.Fatal(err)
	}
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, "its copy cannot be read", downLab, upLab+" --file "+registry.TopologyProfileDefault)
}

func TestCollectCheck_ALostConfigCopyNeedsTheFile(t *testing.T) {
	u := checkConfigInstance(t, labConfig, readyCanton, readySplice, doneConsole)
	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.InputFile)); err != nil {
		t.Fatal(err)
	}
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, "its copy cannot be read", downLab, upLab+" --file <file>")

	source := filepath.Join(t.TempDir(), "other.yaml")
	if err := os.WriteFile(source, []byte(labConfig+"remote:\n  host: build-1\n  user: ci\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readState(t, "lab")
	s.Topology.Source = source
	writeState(t, s)
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckFail, "its copy cannot be read", downLab, upLab+" --file "+source+" --ignore-remote")

	markStopped(t, "lab")
	u.mustUp("lab", labConfig)
	requireResult(t, collectCheck(t, "lab"), "registry.config", types.CheckPass, "")
}

func TestCollectCheck_AnUnreadableRecordOfAFileUsesTheSavedCopy(t *testing.T) {
	config := strings.Replace(labConfig, "spliceVersion: 0.10.2\n", "", 1)
	u := checkConfigInstance(t, config)
	path := registry.PathFor("lab")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	version, _ := localnetconfig.DefaultSpliceVersion()
	saved := filepath.Join(configDir("lab"), localnetconfig.InputFile)
	requireResult(t, collectCheck(t, "lab"), "registry.state", types.CheckFail, "relative paths",
		"mv "+path+" "+path+".broken", upLab+" --file "+saved+" --version "+version)

	if err := os.Rename(path, path+".broken"); err != nil {
		t.Fatal(err)
	}
	in, err := localnetconfig.ReadInput(saved)
	if err != nil {
		t.Fatal(err)
	}
	rec := &upRecorder{}
	if code := u.run(rec, &UpOptions{Name: "lab", Version: version, Config: in}); code != exitcode.ExitSuccess {
		t.Fatalf("the remedy failed at %s: %s", rec.failed, rec.cause)
	}
	requireResult(t, collectCheck(t, "lab", "registry"), "registry.config", types.CheckPass, "")

	if err := os.Remove(filepath.Join(configDir("lab"), localnetconfig.PlanFile)); err != nil {
		t.Fatal(err)
	}
	requireResult(t, collectCheck(t, "lab", "registry"), "registry.config", types.CheckFail, "its saved plan is missing",
		"cp "+saved+" lab.localnet.yaml", downLab, removeLab, upLab+" --file lab.localnet.yaml --version "+version)
}

func TestCreateWithFile_KeepsTheVersionOfTheInstance(t *testing.T) {
	isolateWithoutDocker(t)
	dir := t.TempDir()
	pinned, open := filepath.Join(dir, "pinned.yaml"), filepath.Join(dir, "open.yaml")
	for path, content := range map[string]string{pinned: labConfig, open: strings.Replace(labConfig, "spliceVersion: 0.10.2\n", "", 1)} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := &instanceCheck{name: "lab"}
	for _, tt := range []struct{ file, version, want string }{
		{pinned, "0.10.4", " --file " + pinned},
		{open, "0.10.4", " --file " + open + " --version 0.10.4"},
		{open, "0.10.99", " --file " + open + " --version 0.10.99 --allow-uncurated"},
		{"<file>", "0.10.4", " --file <file>"},
	} {
		if got := c.createWithFile(tt.file, tt.file, tt.version); got != upLab+tt.want {
			t.Errorf("createWithFile(%s, %s) = %q", tt.file, tt.version, got)
		}
	}
}

func TestInstanceBusy_IsNotAnUnusableLockFile(t *testing.T) {
	isolateWithoutDocker(t)
	if err := os.WriteFile(filepath.Join(registry.Root(), ".locks"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Lock("lab"); err == nil || errors.Is(err, registry.ErrBusy) {
		t.Fatalf("lock = %v", err)
	}
	if instanceBusy("lab") {
		t.Error("a lock file that cannot be made counts as a running operation")
	}
}
