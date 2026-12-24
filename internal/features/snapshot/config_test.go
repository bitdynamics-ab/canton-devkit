package snapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

const labYAML = "version: 1\nname: lab\n"

func configFile(name, file string) string {
	return filepath.Join(registry.DataDirFor(name), localnetconfig.DirName, file)
}

func seedConfigInstance(t *testing.T, name string, status registry.Status) {
	t.Helper()
	seedInstance(t, name, "0.10.6", status)
	s := readState(t, name)
	s.Topology = registry.BuiltinTopology("0.10.6", nil, nil, nil)
	s.Topology.Source, s.Topology.Digest, s.Topology.Applied = "/lab/localnet.yaml", "sha256:"+name, "sha256:"+name
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	plan := &types.LocalNetConfigPlan{Instance: name, Digest: s.Topology.Applied, Packages: []types.LocalNetConfigPackagePlan{{Name: "assets"}}}
	body, err := localnetconfig.EncodeSavedPlan(plan, []string{"assets"}, map[string][]localnetconfig.ProvisionedDAR{
		"assets": {{Name: "assets-1.0.0", MainPackageID: "aaa"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(configFile(name, ""), 0o755); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string][]byte{localnetconfig.InputFile: []byte(labYAML), localnetconfig.PlanFile: body} {
		if err := os.WriteFile(configFile(name, file), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func capturingDeps() (deps Deps, given func() *snapshotfile.ConfigFiles) {
	deps = registryDeps()
	register := deps.RestoreState
	var config *snapshotfile.ConfigFiles
	deps.RestoreState = func(name string, restore func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error {
		return register(name, func(startLoad func() error) (state *registry.State, _ *snapshotfile.ConfigFiles, err error) {
			state, config, err = restore(startLoad)
			return state, config, err
		})
	}
	return deps, func() *snapshotfile.ConfigFiles { return config }
}

func TestSnapshot_CarriesTheConfigAndThePlan(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{Dump: []byte("-- dump\n"), DBCount: 2})
	seedConfigInstance(t, "lab", registry.StatusRunning)
	plan, err := os.ReadFile(configFile("lab", localnetconfig.PlanFile))
	if err != nil {
		t.Fatal(err)
	}
	src, _ := takeSnapshot(t, "lab")
	h := readArchiveHeader(t, src)
	if want := []types.SnapshotPackage{{Package: "assets", DAR: "assets-1.0.0", MainPackageID: "aaa"}}; h.SchemaVersion != 5 || !slices.Equal(h.Packages, want) {
		t.Errorf("schema %d, packages %v, want 5 and %v", h.SchemaVersion, h.Packages, want)
	}

	for _, target := range []string{"lab", "clone", "plain"} {
		t.Run(target, func(t *testing.T) {
			isolate(t)
			if target == "plain" {
				seedInstance(t, target, "0.10.6", registry.StatusStopped)
			} else {
				seedConfigInstance(t, target, registry.StatusStopped)
			}
			deps, given := capturingDeps()
			var out, errBuf bytes.Buffer
			if code := runRestore(context.Background(), &out, &errBuf, deps, target, src, false); code != exitcode.ExitSuccess {
				t.Fatalf("restore code=%d stderr=%q", code, errBuf.String())
			}
			if got := given(); got == nil || string(got.YAML) != labYAML || !bytes.Equal(got.Plan, plan) {
				t.Errorf("config = %+v", got)
			}
			if s := readState(t, target); s.Name != target || s.Topology.Source != "/lab/localnet.yaml" || s.Topology.Applied != "sha256:lab" {
				t.Errorf("restored topology = %+v", s.Topology)
			}
			if !strings.Contains(out.String(), "Restored LocalNet config") {
				t.Errorf("the output does not say that the file was replaced: %q", out.String())
			}
		})
	}
}

func TestSnapshot_OfAPlainInstanceCarriesNoConfig(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{Dump: []byte("-- dump\n"), DBCount: 1})
	seedMultiSync(t, "demo", "")
	src, _ := takeSnapshot(t, "demo")
	if h := readArchiveHeader(t, src); h.SchemaVersion != 4 || h.Packages != nil {
		t.Errorf("header = %+v", h)
	}
	markStopped(t, readState(t, "demo"))
	deps, given := capturingDeps()
	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, deps, "demo", src, false); code != exitcode.ExitSuccess || given() != nil {
		t.Errorf("code=%d stderr=%q, config %+v", code, errBuf.String(), given())
	}
	if strings.Contains(out.String(), "LocalNet config") {
		t.Errorf("out = %q", out.String())
	}

	seedConfigInstance(t, "lab", registry.StatusStopped)
	out.Reset()
	if code := runRestore(context.Background(), &out, &errBuf, deps, "lab", src, true); code != exitcode.ExitSuccess || !strings.Contains(out.String(), "Removed LocalNet config") {
		t.Errorf("into an instance with a file: code=%d stderr=%q out=%q", code, errBuf.String(), out.String())
	}
}

func TestSnapshotAndRestoreRoutes_CarryTheConfig(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{Dump: []byte("-- dump\n"), DBCount: 2})
	seedConfigInstance(t, "lab", registry.StatusRunning)
	deps, given := capturingDeps()
	srv, _ := snapshotMuxWithHub(t, deps)
	resp, err := http.Post(srv.URL+"/api/instances/lab/snapshot", "application/octet-stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot = %d %s, %v", resp.StatusCode, body, err)
	}
	src := filepath.Join(t.TempDir(), "lab.tgz")
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	seedInstance(t, "clone", "0.10.6", registry.StatusStopped)
	if status, body := postRestore(t, srv, "clone", src); status != http.StatusOK || configChange(t, body) != "restored" {
		t.Fatalf("restore = %d %s", status, body)
	}
	if got := given(); got == nil || string(got.YAML) != labYAML {
		t.Errorf("config = %+v", got)
	}
}

func configChange(t *testing.T, body string) any {
	t.Helper()
	var response map[string]any
	if err := json.Unmarshal([]byte(body), &response); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return response["config"]
}

func TestRestoreRoute_SaysThatThePlainSnapshotTookTheConfigAway(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{Dump: []byte("-- dump\n"), DBCount: 1})
	seedInstance(t, "plain", "0.10.6", registry.StatusRunning)
	src, _ := takeSnapshot(t, "plain")
	seedConfigInstance(t, "lab", registry.StatusStopped)
	seedInstance(t, "other", "0.10.6", registry.StatusStopped)
	srv, _ := snapshotMuxWithHub(t, registryDeps())
	for name, want := range map[string]any{"lab": "removed", "other": nil} {
		if status, body := postRestore(t, srv, name, src); status != http.StatusOK || configChange(t, body) != want {
			t.Errorf("restore into %s = %d %s, want config %v", name, status, body, want)
		}
	}
}

func TestSnapshot_NeedsTheAppliedConfigBeforeItPausesTheNodes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T)
		want   string
	}{
		{"no file", func(t *testing.T) {
			if err := os.Remove(configFile("lab", localnetconfig.InputFile)); err != nil {
				t.Fatal(err)
			}
		}, "write it again with `localnet config apply lab --file <file>`"},
		{"no plan", func(t *testing.T) {
			if err := os.Remove(configFile("lab", localnetconfig.PlanFile)); err != nil {
				t.Fatal(err)
			}
		}, "DevKit cannot take a snapshot of the instance without its saved plan"},
		{"an up that did not finish", func(t *testing.T) {
			s := readState(t, "lab")
			s.Topology.ApplyPending = true
			if err := registry.Write(s); err != nil {
				t.Fatal(err)
			}
		}, "the last up with it did not finish; finish it with `localnet down lab` and `localnet up lab`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			fake := &fakeArchiver{}
			installFake(t, fake)
			seedConfigInstance(t, "lab", registry.StatusRunning)
			tc.change(t)
			var out, errBuf bytes.Buffer
			dst := filepath.Join(t.TempDir(), "lab.tgz")
			if code := runSnapshot(context.Background(), &out, &errBuf, "lab", dst); code != exitcode.ExitUserError ||
				!strings.Contains(errBuf.String(), `the snapshot has to hold the LocalNet config of "lab"`) || !strings.Contains(errBuf.String(), tc.want) {
				t.Errorf("code=%d stderr=%q", code, errBuf.String())
			}
			if _, err := os.Stat(dst); fake.Quiesced || !os.IsNotExist(err) {
				t.Errorf("quiesced %v, archive %v", fake.Quiesced, err)
			}
		})
	}
}

func TestRestore_RefusesAConfigInstanceWithoutItsFile(t *testing.T) {
	isolate(t)
	fake := &fakeArchiver{}
	installFake(t, fake)
	seedConfigInstance(t, "lab", registry.StatusStopped)
	before := recordOf(t, "lab")
	dump := []byte("-- dump\n")
	src := filepath.Join(t.TempDir(), "old.tgz")
	writeArchive(t, src, validHeader("lab", "0.10.6", dump), readState(t, "lab"), dump)
	if code, stderr := restoreInto(t, "lab", src, true); code != exitcode.ExitUserError || !strings.Contains(stderr, "but the archive does not hold the file; take the snapshot again") {
		t.Errorf("code=%d stderr=%q", code, stderr)
	}
	if fake.RestoredVolume != "" || recordOf(t, "lab") != before {
		t.Error("a refused snapshot changed the instance")
	}
}
