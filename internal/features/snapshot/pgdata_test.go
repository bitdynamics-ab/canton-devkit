package snapshot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func readArchiveHeader(t *testing.T, path string) types.Snapshot {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	if _, err := tr.Next(); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(tr)
	if err != nil {
		t.Fatal(err)
	}
	var h types.Snapshot
	if err := json.Unmarshal(body, &h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSnapshot_Postgres18RoundTripUsesRootDataMount(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Cleanup(func() { buildinfo.SetVersion("") })
	buildinfo.SetVersion("1.4.0")
	seedInstance(t, "demo", "0.10.4", registry.StatusRunning)
	installFake(t, &fakeArchiver{Image: "postgres:18.6-trixie@sha256:abc"})

	dest := filepath.Join(t.TempDir(), "snap.tgz")
	var out, errBuf bytes.Buffer
	if code := runSnapshot(context.Background(), &out, &errBuf, registryDeps(), "demo", dest); code != exitcode.ExitSuccess {
		t.Fatalf("snapshot code=%d stderr=%q", code, errBuf.String())
	}
	h := readArchiveHeader(t, dest)
	if h.DevKitVersion != "1.4.0" {
		t.Errorf("header devkit_version = %q, want 1.4.0", h.DevKitVersion)
	}
	if h.Database.PgDataMount != pgDataMountMajor18 {
		t.Errorf("header pg_data_mount = %q, want %q", h.Database.PgDataMount, pgDataMountMajor18)
	}

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.10.4", registry.StatusStopped)
	restorer := &fakeArchiver{}
	installFake(t, restorer)
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dest, false); code != exitcode.ExitSuccess {
		t.Fatalf("restore code=%d stderr=%q", code, errBuf.String())
	}
	if restorer.RestoredMount != pgDataMountMajor18 {
		t.Errorf("restore mounted the volume at %q, want %q", restorer.RestoredMount, pgDataMountMajor18)
	}
}

func TestRestore_ArchiveWithoutDataMountDerivesItFromImage(t *testing.T) {
	cases := []struct{ image, want string }{
		{"postgres:14.24-trixie", pgDataMountLegacy},
		{"postgres:18.6-trixie", pgDataMountMajor18},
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

func TestPickDataVolume(t *testing.T) {
	splice010 := parseContainerMounts(
		"volume|/var/lib/postgresql|canton-demo_postgres\n" +
			"bind|/docker-entrypoint-initdb.d|\n")
	splice08 := parseContainerMounts(
		"volume|/var/lib/postgresql/data|canton-demo_postgres\n" +
			"bind|/docker-entrypoint-initdb.d/init.sh|\n")
	both := parseContainerMounts(
		"volume|/var/lib/postgresql/data|canton-demo_postgres\n" +
			"volume|/var/lib/postgresql|3f9a0c\n")
	cases := []struct {
		name       string
		mounts     []containerMount
		image      string
		wantVolume string
		wantMount  string
		wantFound  bool
	}{
		{"splice-0.10-postgres-18", splice010, "postgres:18.6-trixie", "canton-demo_postgres", pgDataMountMajor18, true},
		{"splice-0.8-postgres-14", splice08, "postgres:14.24-trixie", "canton-demo_postgres", pgDataMountLegacy, true},
		{"image-major-picks-between-two", both, "postgres:14", "canton-demo_postgres", pgDataMountLegacy, true},
		{"image-major-picks-root-on-18", both, "postgres:18", "3f9a0c", pgDataMountMajor18, true},
		{"no-data-volume", parseContainerMounts("bind|/var/lib/postgresql|\n"), "postgres:18", "", "", false},
		{"empty-inspect", parseContainerMounts(""), "postgres:18", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			volume, mount, found := pickDataVolume(c.mounts, c.image)
			if volume != c.wantVolume || mount != c.wantMount || found != c.wantFound {
				t.Errorf("pickDataVolume = (%q, %q, %v), want (%q, %q, %v)",
					volume, mount, found, c.wantVolume, c.wantMount, c.wantFound)
			}
		})
	}
}
