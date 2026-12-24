package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
}

func seedMultiSync(t *testing.T, name, identity string) *registry.State {
	t.Helper()
	state := registry.NewState(name, "0.10.6")
	state.Identity = identity
	state.ComposeProject = "canton-" + name
	state.Status = registry.StatusRunning
	state.Profiles = []string{"sv", "app-provider", "app-user", "swagger-ui", registry.TopologyProfileMultiSync}
	state.Topology = registry.BuiltinTopology("0.10.6", state.Profiles, nil, nil)
	state.SynchronizersBootstrapped = true
	state.ImageDigests = map[string]string{"canton": "sha256:c"}
	if err := registry.Write(state); err != nil {
		t.Fatal(err)
	}
	return state
}

func takeSnapshot(t *testing.T, name string) (dst, stderr string) {
	t.Helper()
	dst = filepath.Join(t.TempDir(), name+".tgz")
	var out, errBuf bytes.Buffer
	if code := runSnapshot(context.Background(), &out, &errBuf, name, dst); code != exitcode.ExitSuccess {
		t.Fatalf("snapshot code=%d stderr=%q", code, errBuf.String())
	}
	return dst, errBuf.String()
}

func TestSnapshot_RecordsTheIdentity(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{})
	installParticipants(t, plainParticipants(ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220bb"}))
	state := seedMultiSync(t, "lab", "")

	dst, stderr := takeSnapshot(t, "lab")
	if stderr != "" {
		t.Errorf("stderr = %q", stderr)
	}
	h := readArchiveHeader(t, dst)
	if h.SchemaVersion != 4 || h.Instance != "lab" || h.Identity != "lab" || h.Fingerprint != state.Topology.Fingerprint || h.Fingerprint == "" {
		t.Errorf("header = %+v", h)
	}
	if !reflect.DeepEqual(h.Profiles, state.Profiles) || !reflect.DeepEqual(h.ImageDigests, state.ImageDigests) {
		t.Errorf("profiles = %v, image digests = %v", h.Profiles, h.ImageDigests)
	}
	if want := []types.TopologyParticipant{
		{Name: "app-provider", ParticipantID: "participant::1220p"},
		{Name: "app-user", ParticipantID: "participant::1220u"},
		{Name: "sv", ParticipantID: "sv::1220s"},
	}; !reflect.DeepEqual(h.Participants, want) {
		t.Errorf("participants = %+v", h.Participants)
	}
	if want := []types.SnapshotSynchronizer{
		{Alias: "global", ID: "global-domain::1220aa"},
		{Alias: "app-synchronizer", ID: "app-synchronizer::1220bb"},
	}; !reflect.DeepEqual(h.Synchronizers, want) {
		t.Errorf("synchronizers = %+v", h.Synchronizers)
	}
}

func TestSnapshot_OfARestoredInstanceRecordsItsIdentity(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{})
	seedMultiSync(t, "ci-2", "ci-main")

	dst, _ := takeSnapshot(t, "ci-2")
	if h := readArchiveHeader(t, dst); h.Instance != "ci-2" || h.Identity != "ci-main" {
		t.Errorf("instance = %q, identity = %q", h.Instance, h.Identity)
	}
}

func TestSnapshot_WarnsWhenTheParticipantIDsCannotBeRead(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{})
	ps := plainParticipants()
	ps["sv"].err = errors.New("connection refused")
	installParticipants(t, ps)
	seedInstance(t, "demo", "0.10.4", registry.StatusRunning)

	dst, stderr := takeSnapshot(t, "demo")
	if want := "the snapshot does not record the participant IDs: participant sv did not report its ID: connection refused"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	h := readArchiveHeader(t, dst)
	if len(h.Participants) != 0 || len(h.Synchronizers) != 0 || h.Identity != "demo" {
		t.Errorf("header = %+v", h)
	}
}

func TestSnapshot_ReadsTheParticipantIDsBeforeItPausesTheNodes(t *testing.T) {
	isolate(t)
	ps := plainParticipants()
	fa := &fakeArchiver{}
	fa.OnQuiesce = func() {
		for name, p := range ps {
			if p.opened == 0 {
				t.Errorf("participant %s was not read before the nodes were paused", name)
			}
		}
	}
	installFake(t, fa)
	installParticipants(t, ps)
	seedInstance(t, "demo", "0.10.4", registry.StatusRunning)
	takeSnapshot(t, "demo")
	if !fa.Quiesced {
		t.Error("the nodes were not paused")
	}
}

func markStopped(t *testing.T, state *registry.State) {
	t.Helper()
	state.Status = registry.StatusStopped
	if err := registry.Write(state); err != nil {
		t.Fatal(err)
	}
}

func restoreInto(t *testing.T, name, src string, force bool) (int, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := runRestore(context.Background(), &out, &errBuf, registryDeps(), name, src, force)
	return code, errBuf.String()
}

func readState(t *testing.T, name string) *registry.State {
	t.Helper()
	s, err := registry.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRestore_RefusesAnotherTopologyFingerprintUnlessForced(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{Dump: []byte("-- dump\n"), DBCount: 1})
	multiSync := seedMultiSync(t, "lab", "").Topology.Fingerprint
	src, _ := takeSnapshot(t, "lab")

	seedInstance(t, "other", "0.10.6", registry.StatusStopped)
	plain := readState(t, "other")
	plain.Profiles = []string{"sv", "app-provider", "app-user", "swagger-ui"}
	plain.Topology = registry.BuiltinTopology("0.10.6", plain.Profiles, nil, nil)
	if err := registry.Write(plain); err != nil {
		t.Fatal(err)
	}
	fa := &fakeArchiver{}
	installFake(t, fa)
	want := fmt.Sprintf("topology mismatch: instance %q has topology fingerprint %s, the snapshot %s. "+
		"A restore deletes every database of the instance, also the ones the snapshot does not have. Pass --force to override; %q then has the topology and the LocalNet config of the snapshot, "+
		"or no config if the snapshot has none.",
		"other", plain.Topology.Fingerprint, multiSync, "other")
	if code, stderr := restoreInto(t, "other", src, false); code != exitcode.ExitUserError || !strings.Contains(stderr, want) {
		t.Fatalf("code = %d, stderr = %q, want %q", code, stderr, want)
	}
	if fa.RestoredVolume != "" || readState(t, "other").Identity != "" {
		t.Error("a refused restore changed the instance")
	}

	if code, stderr := restoreInto(t, "other", src, true); code != exitcode.ExitSuccess {
		t.Fatalf("--force: code = %d, stderr = %q", code, stderr)
	}
	got := readState(t, "other")
	if got.Topology.Fingerprint != multiSync || !got.SynchronizersBootstrapped || got.Identity != "lab" {
		t.Errorf("restored state = %+v", got)
	}
}

func TestRestore_ArchiveOfAnOlderSchemaIsComparedByItsProfiles(t *testing.T) {
	isolate(t)
	fake := &fakeArchiver{}
	installFake(t, fake)
	clone := seedMultiSync(t, "clone", "")
	markStopped(t, clone)
	lab := seedMultiSync(t, "lab", "")
	lab.Topology = registry.BuiltinTopology("0.10.6", nil, nil, nil)
	lab.Topology.Fingerprint = "sha256:lab"
	lab.Topology.Source, lab.Topology.Digest = "/lab/localnet.yaml", "sha256:lab"
	markStopped(t, lab)
	dump := []byte("-- dump\n")
	header := validHeader("demo", "0.10.6", dump)
	header.SchemaVersion = 3
	embedded := stateFor(t, "demo", "0.10.6")
	embedded.Profiles = clone.Profiles
	src := filepath.Join(t.TempDir(), "old.tgz")
	writeArchive(t, src, header, embedded, dump)

	before := recordOf(t, "lab")
	want := "topology mismatch: instance \"lab\" has topology fingerprint sha256:lab, the snapshot " + clone.Topology.Fingerprint
	if code, stderr := restoreInto(t, "lab", src, false); code != exitcode.ExitUserError || !strings.Contains(stderr, want) {
		t.Errorf("code = %d, stderr = %q, want %q", code, stderr, want)
	}
	if fake.RestoredVolume != "" || recordOf(t, "lab") != before {
		t.Error("a refused restore changed the instance")
	}

	if code, stderr := restoreInto(t, "clone", src, false); code != exitcode.ExitSuccess {
		t.Fatalf("code = %d, stderr = %q", code, stderr)
	}
	if got := readState(t, "clone"); got.Identity != "demo" {
		t.Errorf("identity = %q, want the instance the archive was taken from", got.Identity)
	}
}

func TestRestore_ASnapshotOfARestoredInstanceKeepsTheFirstIdentity(t *testing.T) {
	isolate(t)
	installFake(t, &fakeArchiver{Dump: []byte("-- dump\n"), DBCount: 1})
	seedMultiSync(t, "ci-2", "ci-main")
	src, _ := takeSnapshot(t, "ci-2")

	markStopped(t, seedMultiSync(t, "ci-3", ""))
	if code, stderr := restoreInto(t, "ci-3", src, false); code != exitcode.ExitSuccess {
		t.Fatalf("code = %d, stderr = %q", code, stderr)
	}
	if got := readState(t, "ci-3"); got.Identity != "ci-main" || got.Name != "ci-3" {
		t.Errorf("name = %q, identity = %q", got.Name, got.Identity)
	}
}

func TestRestore_KeepsTheHostPortsOfTheInstance(t *testing.T) {
	for _, takenFrom := range []string{"ci-main", "demo"} {
		t.Run("a snapshot of "+takenFrom, func(t *testing.T) {
			isolate(t)
			installFake(t, &fakeArchiver{})
			seedInstance(t, "demo", "0.10.6", registry.StatusStopped)
			own := readState(t, "demo").Ports
			embedded := stateFor(t, takenFrom, "0.10.6")
			embedded.Ports = map[string]int{"app_user_ui": 1, "participant_ledger_app-user": 2, "postgres": 3}
			dump := []byte("-- dump\n")
			src := filepath.Join(t.TempDir(), "ci.tgz")
			writeArchive(t, src, validHeader(takenFrom, "0.10.6", dump), embedded, dump)

			if code, stderr := restoreInto(t, "demo", src, false); code != exitcode.ExitSuccess {
				t.Fatalf("code = %d, stderr = %q", code, stderr)
			}
			if got := readState(t, "demo").Ports; !maps.Equal(got, own) {
				t.Errorf("ports = %v, want %v", got, own)
			}
		})
	}
}

func TestRestore_RefusesAnIdentityThatIsNotAnInstanceName(t *testing.T) {
	isolate(t)
	fa := &fakeArchiver{}
	installFake(t, fa)
	seedInstance(t, "demo", "0.10.6", registry.StatusStopped)
	dump := []byte("-- dump\n")
	header := validHeader("demo", "0.10.6", dump)
	header.Identity = "demo\nIMAGE_REPO=example.com/"
	src := filepath.Join(t.TempDir(), "bad.tgz")
	writeArchive(t, src, header, stateFor(t, "demo", "0.10.6"), dump)

	if code, stderr := restoreInto(t, "demo", src, true); code != exitcode.ExitUserError || !strings.Contains(stderr, "corrupt archive: identity") {
		t.Errorf("code = %d, stderr = %q", code, stderr)
	}
	if fa.RestoredVolume != "" {
		t.Error("the database was loaded")
	}
}
