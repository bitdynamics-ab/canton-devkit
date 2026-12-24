package snapshot

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

func readArchiveHeader(t *testing.T, path string) types.Snapshot {
	t.Helper()
	archive, err := snapshotfile.Open(snapshotfile.Source{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	return *archive.Header
}

func TestSnapshot_Postgres18RoundTripUsesRootDataMount(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Cleanup(func() { buildinfo.SetVersion("") })
	buildinfo.SetVersion("1.4.0")
	seedInstance(t, "demo", "0.10.4", registry.StatusRunning)
	installFake(t, &fakeArchiver{Image: "postgres:18.6-trixie@sha256:abc"})

	dest := filepath.Join(t.TempDir(), "snap.tgz")
	var out, errBuf bytes.Buffer
	if code := runSnapshot(context.Background(), &out, &errBuf, "demo", dest); code != exitcode.ExitSuccess {
		t.Fatalf("snapshot code=%d stderr=%q", code, errBuf.String())
	}
	h := readArchiveHeader(t, dest)
	if h.DevKitVersion != "1.4.0" {
		t.Errorf("header devkit_version = %q, want 1.4.0", h.DevKitVersion)
	}
	if h.Database.PgDataMount != snapshotfile.DataMountMajor18 {
		t.Errorf("header pg_data_mount = %q, want %q", h.Database.PgDataMount, snapshotfile.DataMountMajor18)
	}

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.10.4", registry.StatusStopped)
	restorer := &fakeArchiver{}
	installFake(t, restorer)
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dest, false); code != exitcode.ExitSuccess {
		t.Fatalf("restore code=%d stderr=%q", code, errBuf.String())
	}
	if restorer.RestoredMount != snapshotfile.DataMountMajor18 {
		t.Errorf("restore mounted the volume at %q, want %q", restorer.RestoredMount, snapshotfile.DataMountMajor18)
	}
}

func TestRestore_ArchiveWithoutDataMountDerivesItFromImage(t *testing.T) {
	cases := []struct{ image, want string }{
		{"postgres:14.24-trixie", snapshotfile.DataMountLegacy},
		{"postgres:18.6-trixie", snapshotfile.DataMountMajor18},
	}
	for _, c := range cases {
		t.Run(c.image, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
			restorer := &fakeArchiver{}
			installFake(t, restorer)
			dump := []byte("-- pg_dumpall\n")
			h := validHeader("demo", "0.6.4", dump)
			h.Database.PostgresImage = c.image
			dst := filepath.Join(t.TempDir(), "v2.tgz")
			writeArchive(t, dst, h, stateFor(t, "demo", "0.6.4"), dump)

			var out, errBuf bytes.Buffer
			if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitSuccess {
				t.Fatalf("restore code=%d stderr=%q", code, errBuf.String())
			}
			if restorer.RestoredMount != c.want {
				t.Errorf("restore mounted the volume at %q, want %q", restorer.RestoredMount, c.want)
			}
		})
	}
}

func TestRestore_RefusesUnknownDataMount(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	restorer := &fakeArchiver{}
	installFake(t, restorer)
	dump := []byte("-- pg_dumpall\n")
	h := validHeader("demo", "0.6.4", dump)
	h.Database.PgDataMount = "/etc"
	dst := filepath.Join(t.TempDir(), "hostile.tgz")
	writeArchive(t, dst, h, stateFor(t, "demo", "0.6.4"), dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("restore code=%d, want ExitUserError; stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "pg_data_mount") {
		t.Errorf("stderr=%q", errBuf.String())
	}
	if restorer.Restored != nil {
		t.Error("restore loaded a dump despite the unsupported mount")
	}
}
