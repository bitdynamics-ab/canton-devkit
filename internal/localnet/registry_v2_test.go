package localnet

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func TestRunUp_RecordsSchemaV2Fields(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "v2-fields"
	code, output := runUpWithStub(t, name, &composeRunnerStub{})
	if code != ExitSuccess {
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
	if s.HostBinding == nil || s.HostBinding.Mode != registry.HostBindingLoopback || s.Host == nil || s.Host.Kind != registry.HostKindLocal {
		t.Errorf("host_binding/host = %+v/%+v", s.HostBinding, s.Host)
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
	for _, want := range []Step{StepResolveVersion, StepAcquireLock, StepFetchSplice, StepPersistState, StepStartServices, StepWaitHealthy} {
		if !slices.Contains(steps, string(want)) {
			t.Errorf("last_up_timings missing %s: %v", want, steps)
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

func TestWriteContainerRenameOverlay_LabelsEveryService(t *testing.T) {
	path, err := WriteContainerRenameOverlay(t.TempDir(), "alice-", ComposeLabels("alice", "sha256:abc"), builtinParticipants())
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "    labels:\n" +
		"      io.canton-devkit.fingerprint: \"sha256:abc\"\n" +
		"      io.canton-devkit.instance: \"alice\"\n" +
		"      io.canton-devkit.schema: \"2\"\n"
	if got := strings.Count(string(body), want); got != len(composeContainers(builtinParticipants())) {
		t.Errorf("label block appears %d times, want once per service (%d)\n%s", got, len(composeContainers(builtinParticipants())), body)
	}
}

func TestRecordGeneratedFiles_SkipsFilesOutsideTheDataDir(t *testing.T) {
	dataDir := t.TempDir()
	inside := filepath.Join(dataDir, "containers.yaml")
	custom := filepath.Join(dataDir, "pqs.yaml")
	outside := filepath.Join(t.TempDir(), "compose.yaml")
	for _, p := range []string{inside, custom, outside} {
		if err := os.WriteFile(p, []byte("services: {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := RecordGeneratedFiles(dataDir, []string{"compose.yaml", inside, custom, outside, filepath.Join(dataDir, "missing.yaml")})
	if len(got) != 2 {
		t.Fatalf("got %+v, want two files inside the data dir", got)
	}
	if got[0].Path != "containers.yaml" || got[0].Generator != "container-rename" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].Path != "pqs.yaml" || got[1].Generator != "pqs" {
		t.Errorf("second = %+v", got[1])
	}
	sum := sha256.Sum256([]byte("services: {}\n"))
	if want := "sha256:" + hex.EncodeToString(sum[:]); got[0].SHA256 != want {
		t.Errorf("sha256 = %q, want %q", got[0].SHA256, want)
	}
}

func TestStepTimer_RecordsFinishedStepsOnly(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	timer := newStepTimer(NopProgress{})
	timer.now = func() time.Time { return clock }
	timer.StartStep(StepPreflight, "")
	clock = clock.Add(300 * time.Millisecond)
	timer.FinishStep(StepPreflight, "")
	timer.StartStep(StepStartServices, "")
	timer.FailStep(StepStartServices, "boom", nil)
	got := timer.Timings()
	if len(got) != 1 || got[0].Step != string(StepPreflight) || got[0].Ms != 300 {
		t.Errorf("timings = %+v", got)
	}
}

func TestSidecarProfilesMatchObservabilityProfiles(t *testing.T) {
	want := []string{ObservabilityProfileName, PrometheusProfileName, GrafanaProfileName}
	got := registry.SidecarProfiles()
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("registry.SidecarProfiles() = %v, want the observability profiles %v", got, want)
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
	if code != ExitUserError {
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
