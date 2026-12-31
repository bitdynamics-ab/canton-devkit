package localnetconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func savedInstance(t *testing.T, started bool) *registry.State {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	f, _ := Parse([]byte(labConfig))
	plan, _ := NewPlan(f, PlanInput{Instance: "lab"})
	dir := t.TempDir()
	if err := Save(dir, &Input{YAML: []byte(labConfig)}, plan); err != nil {
		t.Fatal(err)
	}
	s := registry.NewState("lab", plan.SpliceVersion)
	s.DataDir = dir
	s.Topology = &registry.Topology{ConfigSource: "/lab/localnet.yaml", ConfigDirs: []string{"/lab"}, ConfigDigest: plan.Digest, ConfigStarted: started, DamlProject: "/lab/app"}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSavedInputIsTheCopyOfTheInstance(t *testing.T) {
	s := savedInstance(t, true)
	in, err := SavedInput(s)
	if err != nil || string(in.YAML) != labConfig || in.Source != "/lab/localnet.yaml" || in.Dirs[0] != "/lab" || in.Project.Dir != "/lab/app" {
		t.Fatalf("SavedInput = %+v, %v", in, err)
	}
	if err := os.Remove(filepath.Join(s.DataDir, DirName, inputFile)); err != nil {
		t.Fatal(err)
	}
	if in, err := SavedInput(s); err == nil || !strings.Contains(err.Error(), "pass the file again with --file") {
		t.Errorf("SavedInput without its copy = %+v, %v", in, err)
	}
	for _, plain := range []*registry.State{nil, registry.NewState("plain", "0.10.2")} {
		if in, err := SavedInput(plain); in != nil || err != nil {
			t.Errorf("SavedInput of an instance without a file = %+v, %v", in, err)
		}
	}
}

func TestInstanceBaseline(t *testing.T) {
	t.Run("started from a file", func(t *testing.T) {
		s := savedInstance(t, true)
		b, err := InstanceBaseline("lab")
		if err != nil || b.Basis != BasisSaved || b.Plan == nil || b.Plan.Digest != s.Topology.ConfigDigest {
			t.Fatalf("baseline = %+v, %v", b, err)
		}
		path := filepath.Join(s.DataDir, DirName, planFile)
		for name, content := range map[string]string{"damaged": "{", "newer": `{"schema_version": 99, "plan": {}}`, "empty": `{"schema_version": 1}`} {
			writeFile(t, path, content)
			if b, err := InstanceBaseline("lab"); err == nil || b.Plan != nil {
				t.Errorf("%s plan: baseline = %+v, %v", name, b, err)
			}
		}
	})
	t.Run("never started", func(t *testing.T) {
		s := savedInstance(t, false)
		if b, err := InstanceBaseline("lab"); err != nil || b.Plan != nil || b.SpliceVersion != s.SpliceVersion || b.Project.Dir != "/lab/app" {
			t.Errorf("baseline = %+v, %v", b, err)
		}
	})
	t.Run("not from a file", func(t *testing.T) {
		t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
		if err := registry.Write(registry.NewState("plain", "0.10.2")); err != nil {
			t.Fatal(err)
		}
		if b, err := InstanceBaseline("plain"); err != nil || b.Basis != BasisInferred || b.Plan == nil {
			t.Errorf("baseline = %+v, %v", b, err)
		}
		if b, err := InstanceBaseline("unknown"); err != nil || b.Plan != nil {
			t.Errorf("baseline of an unregistered instance = %+v, %v", b, err)
		}
	})
}
