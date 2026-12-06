package snapshot

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func seedTopologyFiles(t *testing.T, name string, files map[string]string) {
	t.Helper()
	s, err := registry.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	s.Topology = &registry.Topology{Source: "/Users/dev/lab/lab.yaml", Digest: "sha256:abc", Applied: "sha256:abc"}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	dir := localnet.TopologyDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, body := range files {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func snapshotTo(t *testing.T, name string) string {
	t.Helper()
	installFake(t, &FakeArchiver{Dump: []byte("-- dump\n"), DBCount: 2})
	dst := filepath.Join(t.TempDir(), name+".tgz")
	var out, errBuf bytes.Buffer
	if code := RunSnapshot(context.Background(), &out, &errBuf, name, dst); code != localnet.ExitSuccess {
		t.Fatalf("snapshot code=%d stderr=%q", code, errBuf.String())
	}
	return dst
}

func restoreFrom(t *testing.T, name, src string) {
	t.Helper()
	installFake(t, &FakeArchiver{})
	var out, errBuf bytes.Buffer
	if code := RunRestore(context.Background(), &out, &errBuf, name, src, false); code != localnet.ExitSuccess {
		t.Fatalf("restore code=%d stderr=%q", code, errBuf.String())
	}
}

func readTopologyFile(t *testing.T, name, file string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(localnet.TopologyDir(name), file))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestSnapshot_CarriesTheTopologyFileAndPlan(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "lab", "0.10.4", registry.StatusRunning)
	seedTopologyFiles(t, "lab", map[string]string{
		localnet.TopologyInputFile: "version: 1\nname: lab\n",
		localnet.TopologyPlanFile:  `{"schema_version":1}`,
		"verify.json":              `{}`,
	})
	src := snapshotTo(t, "lab")

	for _, target := range []string{"lab", "clone"} {
		t.Run(target, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			seedInstance(t, target, "0.10.4", registry.StatusStopped)
			restoreFrom(t, target, src)

			if got := readTopologyFile(t, target, localnet.TopologyInputFile); got != "version: 1\nname: lab\n" {
				t.Errorf("localnet.yaml = %q", got)
			}
			if got := readTopologyFile(t, target, localnet.TopologyPlanFile); got != `{"schema_version":1}` {
				t.Errorf("plan.json = %q", got)
			}
			if _, err := os.Stat(filepath.Join(localnet.TopologyDir(target), "verify.json")); !os.IsNotExist(err) {
				t.Errorf("only the file and the plan travel with a snapshot, verify.json: %v", err)
			}
			s, err := registry.Read(target)
			if err != nil {
				t.Fatal(err)
			}
			if s.Topology == nil || s.Topology.Applied != "sha256:abc" {
				t.Errorf("restored topology = %+v", s.Topology)
			}
		})
	}
}

func TestRestore_ReplacesTheTopologyFilesOfTheTarget(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "lab", "0.10.4", registry.StatusRunning)
	seedTopologyFiles(t, "lab", map[string]string{localnet.TopologyInputFile: "version: 1\nname: lab\n"})
	src := snapshotTo(t, "lab")

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "lab", "0.10.4", registry.StatusStopped)
	seedTopologyFiles(t, "lab", map[string]string{
		localnet.TopologyInputFile: "version: 1\nname: lab\nvalidators: {}\n",
		localnet.TopologyPlanFile:  `{"schema_version":1,"later":true}`,
	})
	restoreFrom(t, "lab", src)

	if got := readTopologyFile(t, "lab", localnet.TopologyInputFile); got != "version: 1\nname: lab\n" {
		t.Errorf("localnet.yaml = %q", got)
	}
	if _, err := os.Stat(filepath.Join(localnet.TopologyDir("lab"), localnet.TopologyPlanFile)); !os.IsNotExist(err) {
		t.Errorf("a plan the snapshot does not carry must not survive the restore: %v", err)
	}
}

func TestRestore_LeavesAPlainInstanceWithoutTopologyFiles(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.10.4", registry.StatusRunning)
	src := snapshotTo(t, "demo")

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.10.4", registry.StatusStopped)
	restoreFrom(t, "demo", src)
	if _, err := os.Stat(localnet.TopologyDir("demo")); !os.IsNotExist(err) {
		t.Errorf("a plain snapshot wrote topology files: %v", err)
	}
}
