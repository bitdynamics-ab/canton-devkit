package lifecycle

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestRunUp_RecordsSchemaV2Fields(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "v2-fields"
	code, output := runUpWithStub(t, name, &composeRunnerStub{})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\n%s", code, output)
	}
	s, err := registry.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	if s.SchemaVersion != registry.SchemaVersion {
		t.Errorf("schema_version = %d", s.SchemaVersion)
	}
	if s.Topology == nil || s.Topology.Profile != registry.TopologyProfileDefault ||
		!slices.Equal(s.Topology.ParticipantNames(), []string{"app-provider", "app-user", "sv"}) {
		t.Fatalf("topology = %+v", s.Topology)
	}
	if want := registry.BuiltinTopology(s.SpliceVersion, s.Profiles, nil, nil).Fingerprint; s.Topology.Fingerprint != want {
		t.Errorf("fingerprint = %q, want %q", s.Topology.Fingerprint, want)
	}
	if s.DevKitVersion != buildinfo.Version() {
		t.Errorf("devkit_version = %q", s.DevKitVersion)
	}
	if s.HostBinding == nil || s.HostBinding.Mode != registry.HostBindingLoopback {
		t.Errorf("host_binding = %+v", s.HostBinding)
	}

	generators := map[string]string{}
	for _, f := range s.GeneratedFiles {
		generators[f.Path] = f.Generator
		if !strings.HasPrefix(f.SHA256, "sha256:") {
			t.Errorf("%s sha256 = %q", f.Path, f.SHA256)
		}
	}
	for path, gen := range map[string]string{
		"containers.yaml":     "container-rename",
		"loopback-ports.yaml": "loopback-ports",
		"nginx-vhosts.yaml":   "nginx-vhosts",
		"overlay.env":         "overlay-env",
	} {
		if generators[path] != gen {
			t.Errorf("generated file %s = %q, want generator %q (all: %v)", path, generators[path], gen, generators)
		}
	}

	var steps []string
	for _, st := range s.LastUpTimings {
		steps = append(steps, st.Step)
	}
	for _, want := range []progress.Step{stepResolveVersion, stepAcquireLock, stepFetchSplice, stepPersistState, stepStartServices, stepWaitHealthy, stepCaptureJWTs} {
		if !slices.Contains(steps, want.Name) {
			t.Errorf("last_up_timings missing %s: %v", want.Name, steps)
		}
	}

	overlay, err := os.ReadFile(filepath.Join(s.DataDir, "containers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(overlay), `io.canton-devkit.fingerprint: "`+s.Topology.Fingerprint+`"`) {
		t.Errorf("containers.yaml lacks the fingerprint label:\n%s", overlay)
	}
}

func TestOnlyTopologyProfilesChangeTheFingerprint(t *testing.T) {
	topologyProfiles := []string{TokensV2ProfileName}
	fingerprint := func(profiles ...string) string {
		return registry.BuiltinTopology("0.10.2", profiles, nil, nil).Fingerprint
	}
	for _, p := range Feature().Profiles {
		changes := fingerprint(p) != fingerprint()
		if want := slices.Contains(topologyProfiles, p); changes != want {
			t.Errorf("profile %q changes the topology fingerprint = %v, want %v; list a sidecar in sidecars.Profiles, or a topology profile in this test", p, changes, want)
		}
	}
}

func TestRunUp_RefusesAnEntryWrittenByANewerDevKit(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "from-future"
	s := registry.NewState(name, "0.10.2")
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	path := registry.PathFor(name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	future := strings.Replace(string(raw), `"schema_version": 2`, `"schema_version": 3`, 1)
	if err := os.WriteFile(path, []byte(future), 0o600); err != nil {
		t.Fatal(err)
	}

	stub := &composeRunnerStub{}
	code, output := runUpWithStub(t, name, stub)
	if code != exitcode.ExitUserError {
		t.Fatalf("RunUp = %d, want ExitUserError\n%s", code, output)
	}
	if !strings.Contains(output, "newer than this DevKit's 2") {
		t.Errorf("output does not explain the refusal:\n%s", output)
	}
	if stub.upCalls != 0 {
		t.Errorf("compose up ran %d times, want 0", stub.upCalls)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != future {
		t.Error("RunUp rewrote a state file it could not read")
	}
}

func TestRunUp_CorruptEntryRefusalNamesTheFileToMoveAside(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "corrupt"
	path := registry.PathFor(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	stub := &composeRunnerStub{}
	code, output := runUpWithStub(t, name, stub)
	if code != exitcode.ExitUserError {
		t.Fatalf("RunUp = %d, want ExitUserError\n%s", code, output)
	}
	if !strings.Contains(output, "at "+path+",") || !strings.Contains(output, "move it aside") {
		t.Errorf("refusal does not name %s with a move-aside hint:\n%s", path, output)
	}
	if stub.upCalls != 0 {
		t.Errorf("compose up ran %d times, want 0", stub.upCalls)
	}
}
