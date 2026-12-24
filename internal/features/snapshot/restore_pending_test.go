package snapshot

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func recordOf(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(registry.PathFor(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

const deletedAndPending = `The databases "demo" had are deleted, and the database of "demo" was not loaded completely from the snapshot, ` +
	"so its nodes cannot start on it. Load it again with `localnet down demo` and `localnet restore demo --from <file>`, " +
	"or delete the instance with `localnet remove demo`\n"

func TestRestore_AFailedLoadStaysPendingUntilOneSucceeds(t *testing.T) {
	good := archiveOf(t, "0.10.6", nil)
	again := map[string]func(t *testing.T){
		"from the CLI": func(t *testing.T) {
			if code, stderr := restoreInto(t, "demo", good, false); code != exitcode.ExitSuccess {
				t.Errorf("code = %d, stderr = %q", code, stderr)
			}
		},
		"from the API": func(t *testing.T) {
			if status, body := postRestore(t, snapshotMux(t), "demo", good); status != http.StatusOK {
				t.Errorf("status %d: %s", status, body)
			}
		},
	}
	for from, restoreAgain := range again {
		t.Run("then again "+from, func(t *testing.T) {
			isolate(t)
			seedInstance(t, "demo", "0.10.6", registry.StatusStopped)
			pendingInLoad := false
			installFake(t, &fakeArchiver{
				LoadErr: errors.New("psql restore: signal: killed"),
				OnLoad:  func() { pendingInLoad = readState(t, "demo").RestorePending },
			})
			want := "restore database: psql restore: signal: killed. " + deletedAndPending
			if code, stderr := restoreInto(t, "demo", good, false); code != exitcode.ExitRuntimeFailure || stderr != want {
				t.Fatalf("code = %d, stderr = %q, want %q", code, stderr, want)
			}
			if s := readState(t, "demo"); !pendingInLoad || !s.RestorePending || s.Status != registry.StatusStopped {
				t.Errorf("pending in the load %v, after it %v, status %s", pendingInLoad, s.RestorePending, s.Status)
			}
			installFake(t, &fakeArchiver{})
			restoreAgain(t)
			if s := readState(t, "demo"); s.RestorePending {
				t.Error("still pending after a restore that succeeded")
			}
		})
	}
}

func TestRestore_LeavesTheRecordAsItWasUntilTheLoadStarts(t *testing.T) {
	notAnArchive := filepath.Join(t.TempDir(), "notes.tgz")
	if err := os.WriteFile(notAnArchive, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	cut := archiveOf(t, "0.10.6", nil)
	info, err := os.Stat(cut)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(cut, info.Size()-4); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "empty.tgz")
	writeArchive(t, empty, validHeader("demo", "0.10.6", nil), stateFor(t, "demo", "0.10.6"), nil)
	for _, tc := range []struct {
		name string
		src  string
		fake fakeArchiver
		want string
	}{
		{name: "an archive that was cut short", src: cut, want: "read " + cut + " to its end: unexpected EOF"},
		{name: "a dump with another checksum", src: archiveOf(t, "0.10.6", func(h *types.Snapshot) { h.Database.ContentSHA = "sha256:00" }), want: "dump SHA mismatch"},
		{name: "a mount in place of a volume", src: archiveOf(t, "0.10.6", func(h *types.Snapshot) { h.Database.VolumeSuffix = "postgres:/etc" }), want: `volume_suffix "postgres:/etc" is not part of a Docker volume name`},
		{name: "an empty dump", src: empty, want: "the database dump in the archive is empty"},
		{name: "no space for a dump whose size the header leaves out", src: archiveOf(t, "0.10.6", func(h *types.Snapshot) { h.Database.SizeBytes = 0 }), fake: fakeArchiver{Available: 1}, want: "insufficient disk space"},
		{name: "not an archive", src: notAnArchive, want: "gzip " + notAnArchive},
		{name: "another Splice version", src: archiveOf(t, "0.10.5", nil), want: "Splice version mismatch"},
		{name: "another topology", src: archiveOf(t, "0.10.6", func(h *types.Snapshot) { h.Fingerprint = "sha256:00" }), want: "topology mismatch"},
		{name: "containers still running", src: archiveOf(t, "0.10.6", nil), fake: fakeArchiver{Running: true}, want: "still has running containers"},
		{name: "containers that Docker cannot list", src: archiveOf(t, "0.10.6", nil), fake: fakeArchiver{RunningErr: errors.New("docker ps: exit status 1")}, want: `cannot tell whether the containers of "demo" run: docker ps: exit status 1`},
		{name: "no Postgres to load it with", src: archiveOf(t, "0.10.6", nil), fake: fakeArchiver{RestoreErr: errors.New("start restore container: no such image")}, want: "no such image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			seedInstance(t, "demo", "0.10.6", registry.StatusStopped)
			before := recordOf(t, "demo")
			installFake(t, &tc.fake)
			if code, stderr := restoreInto(t, "demo", tc.src, false); code == exitcode.ExitSuccess || !strings.Contains(stderr, tc.want) || strings.Contains(stderr, "are deleted") {
				t.Errorf("code = %d, stderr = %q, want %q", code, stderr, tc.want)
			}
			if after := recordOf(t, "demo"); after != before || tc.fake.RestoredVolume != "" {
				t.Errorf("loaded into %q, the record changed\nfrom %s\nto   %s", tc.fake.RestoredVolume, before, after)
			}
		})
	}
}
