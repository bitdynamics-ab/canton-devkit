package snapshot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func installFake(t *testing.T, fa *fakeArchiver) {
	t.Helper()
	restore := setArchiverForTest(fa)
	t.Cleanup(restore)
}

func seedInstance(t *testing.T, name, version string, status registry.Status) {
	t.Helper()
	s := registry.NewState(name, version)
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Status = status
	s.Ports = map[string]int{
		"app_user_ui":                 4485,
		"participant_ledger_app-user": 4489,
	}
	s.Credentials = map[string]registry.Credential{
		"app-user": {Role: "app-user", User: "ledger-api-user", Audience: "aud", JWT: "eyJ.app-user-jwt"},
		"sv":       {Role: "sv", User: "sv-user", Audience: "sv-aud", JWT: "eyJ.sigsv"},
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func sha256Of(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

func validHeader(name, version string, dump []byte) types.Snapshot {
	return types.Snapshot{
		SchemaVersion: snapshotSchemaVersion,
		Instance:      name,
		SpliceVersion: version,
		CreatedAt:     "2026-06-14T00:00:00Z",
		DevKitVersion: "dev",
		Database: &types.SnapshotDatabase{
			Engine:        "postgresql",
			PostgresImage: "postgres:14",
			User:          "cnadmin",
			VolumeSuffix:  "postgres",
			DatabaseCount: 3,
			SizeBytes:     int64(len(dump)),
			ContentSHA:    sha256Of(dump),
		},
	}
}

func writeArchive(t *testing.T, dst string, header types.Snapshot, state *registry.State, dump []byte) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	write := func(name string, body []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o600}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	hb, _ := json.MarshalIndent(header, "", "  ")
	write(archiveHeaderName, hb)
	sb, _ := json.MarshalIndent(state, "", "  ")
	write(archiveStateName, sb)
	write(archiveDumpName, dump)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func stateFor(t *testing.T, name, version string) *registry.State {
	t.Helper()
	s := registry.NewState(name, version)
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.Status = registry.StatusStopped
	return s
}

func TestSnapshot_RoundTrip(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusRunning)

	dump := []byte("-- pg_dumpall --clean\nCREATE DATABASE x;\n")
	faSnap := &fakeArchiver{Dump: dump, DBCount: 3}
	installFake(t, faSnap)

	dest := filepath.Join(t.TempDir(), "snap.tgz")
	var out, errBuf bytes.Buffer
	if code := runSnapshot(context.Background(), &out, &errBuf, registryDeps(), "demo", dest); code != exitcode.ExitSuccess {
		t.Fatalf("snapshot code=%d stderr=%q", code, errBuf.String())
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("archive not written: %v", err)
	}
	if !faSnap.Quiesced || !faSnap.Resumed {
		t.Errorf("snapshot must quiesce+resume writers: quiesced=%v resumed=%v", faSnap.Quiesced, faSnap.Resumed)
	}

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	fa2 := &fakeArchiver{}
	installFake(t, fa2)
	out.Reset()
	errBuf.Reset()
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dest, false); code != exitcode.ExitSuccess {
		t.Fatalf("restore code=%d stderr=%q", code, errBuf.String())
	}

	if !bytes.Equal(fa2.Restored, dump) {
		t.Errorf("restored dump mismatch: got %q want %q", fa2.Restored, dump)
	}
	if fa2.RestoredVolume != "canton-demo_postgres" {
		t.Errorf("restore volume = %q, want canton-demo_postgres", fa2.RestoredVolume)
	}

	got, err := registry.Read("demo")
	if err != nil {
		t.Fatalf("registry not re-registered: %v", err)
	}
	if got.SpliceVersion != "0.6.4" || got.ComposeProject != "canton-demo" {
		t.Errorf("registry round-trip wrong: %+v", got)
	}
	if got.Status != registry.StatusStopped {
		t.Errorf("restored Status=%q want stopped", got.Status)
	}
	if got.Ports["participant_ledger_app-user"] != 4489 {
		t.Errorf("port not preserved: %+v", got.Ports)
	}
	if c, ok := got.Credentials["app-user"]; !ok || c.JWT != "eyJ.app-user-jwt" {
		t.Errorf("credential not preserved: %+v", got.Credentials)
	}
}

func TestSnapshot_RefusesStoppedInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	installFake(t, &fakeArchiver{})

	var out, errBuf bytes.Buffer
	code := runSnapshot(context.Background(), &out, &errBuf, registryDeps(), "demo", filepath.Join(t.TempDir(), "s.tgz"))
	if code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError", code)
	}
	if !strings.Contains(errBuf.String(), "not running") {
		t.Errorf("stderr should explain the instance must be running, got %q", errBuf.String())
	}
}

func TestSnapshot_NotFoundIsUserError(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	installFake(t, &fakeArchiver{})
	var out, errBuf bytes.Buffer
	if code := runSnapshot(context.Background(), &out, &errBuf, registryDeps(), "ghost", filepath.Join(t.TempDir(), "s.tgz")); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError", code)
	}
}

func TestSnapshot_ResumesWritersOnDumpFailure(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusRunning)
	fa := &fakeArchiver{DumpErr: errors.New("pg_dumpall boom")}
	installFake(t, fa)

	var out, errBuf bytes.Buffer
	if code := runSnapshot(context.Background(), &out, &errBuf, registryDeps(), "demo", filepath.Join(t.TempDir(), "s.tgz")); code == exitcode.ExitSuccess {
		t.Fatal("expected failure on dump error")
	}
	if !fa.Quiesced || !fa.Resumed {
		t.Errorf("writers must be resumed even when the dump fails: quiesced=%v resumed=%v", fa.Quiesced, fa.Resumed)
	}
}

func TestRestore_RefusesVolumeFormatArchive(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	installFake(t, &fakeArchiver{})
	dst := filepath.Join(t.TempDir(), "v1.tgz")
	h := types.Snapshot{SchemaVersion: 1, Instance: "demo", SpliceVersion: "0.6.4"}
	writeArchive(t, dst, h, stateFor(t, "demo", "0.6.4"), []byte("ignored"))

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError", code)
	}
	if !strings.Contains(errBuf.String(), "predates the database-dump format") {
		t.Errorf("stderr=%q", errBuf.String())
	}
}

func TestRestore_RefusesNewerSchema(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	installFake(t, &fakeArchiver{})
	dst := filepath.Join(t.TempDir(), "newer.tgz")
	dump := []byte("dump")
	h := validHeader("demo", "0.6.4", dump)
	h.SchemaVersion = snapshotSchemaVersion + 1
	writeArchive(t, dst, h, stateFor(t, "demo", "0.6.4"), dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError", code)
	}
	if !strings.Contains(errBuf.String(), "newer than") {
		t.Errorf("stderr=%q", errBuf.String())
	}
}

func TestRestore_AcceptsHeaderSchemaUpToCurrent(t *testing.T) {
	for _, v := range []int{2, 3} {
		t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
		seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
		fa := &fakeArchiver{}
		installFake(t, fa)
		dst := filepath.Join(t.TempDir(), "a.tgz")
		dump := []byte("dump")
		h := validHeader("demo", "0.6.4", dump)
		h.SchemaVersion = v
		writeArchive(t, dst, h, stateFor(t, "demo", "0.6.4"), dump)

		var out, errBuf bytes.Buffer
		if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitSuccess {
			t.Fatalf("header schema %d: code=%d stderr=%q", v, code, errBuf.String())
		}
		if !bytes.Equal(fa.Restored, dump) {
			t.Errorf("header schema %d: restored dump = %q, want %q", v, fa.Restored, dump)
		}
	}
}

func TestRestore_RefusesEmbeddedStateFromNewerRegistrySchema(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	before, err := os.ReadFile(registry.PathFor("demo"))
	if err != nil {
		t.Fatal(err)
	}
	fa := &fakeArchiver{}
	installFake(t, fa)
	dst := filepath.Join(t.TempDir(), "future-state.tgz")
	dump := []byte("dump")
	embedded := stateFor(t, "demo", "0.6.4")
	embedded.SchemaVersion = registry.SchemaVersion + 1
	writeArchive(t, dst, validHeader("demo", "0.6.4", dump), embedded, dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError", code)
	}
	if !strings.Contains(errBuf.String(), "newer than") {
		t.Errorf("stderr=%q", errBuf.String())
	}
	if fa.RestoredVolume != "" || fa.Restored != nil {
		t.Errorf("database restore ran before the schema check: volume=%q bytes=%q", fa.RestoredVolume, fa.Restored)
	}
	after, err := os.ReadFile(registry.PathFor("demo"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("state.json changed on a refused restore:\nbefore %s\nafter  %s", before, after)
	}
}

func TestRestore_MigratesEmbeddedV1State(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	fa := &fakeArchiver{}
	installFake(t, fa)
	dst := filepath.Join(t.TempDir(), "v1-state.tgz")
	dump := []byte("dump")
	embedded := stateFor(t, "demo", "0.6.4")
	embedded.SchemaVersion = 1
	writeArchive(t, dst, validHeader("demo", "0.6.4", dump), embedded, dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitSuccess {
		t.Fatalf("code=%d stderr=%q", code, errBuf.String())
	}
	if !bytes.Equal(fa.Restored, dump) {
		t.Errorf("restored dump = %q, want %q", fa.Restored, dump)
	}
	got, err := registry.Read("demo")
	if err != nil {
		t.Fatalf("read restored state: %v", err)
	}
	if got.SchemaVersion != registry.SchemaVersion || got.Topology == nil {
		t.Errorf("embedded v1 state not migrated: schema=%d topology=%v", got.SchemaVersion, got.Topology)
	}
}

func TestRestore_RefusesRunningInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusRunning)
	installFake(t, &fakeArchiver{})
	dst := filepath.Join(t.TempDir(), "a.tgz")
	dump := []byte("dump")
	writeArchive(t, dst, validHeader("demo", "0.6.4", dump), stateFor(t, "demo", "0.6.4"), dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError", code)
	}
	if !strings.Contains(errBuf.String(), "running") {
		t.Errorf("stderr=%q", errBuf.String())
	}
}

func TestRestore_RefusesUnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	installFake(t, &fakeArchiver{})
	dst := filepath.Join(t.TempDir(), "a.tgz")
	dump := []byte("dump")
	writeArchive(t, dst, validHeader("ghost", "0.6.4", dump), stateFor(t, "ghost", "0.6.4"), dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "ghost", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError (instance never up)", code)
	}
	if !strings.Contains(errBuf.String(), "not found") || !strings.Contains(errBuf.String(), "localnet up") {
		t.Errorf("expected 'not found / run localnet up first', stderr=%q", errBuf.String())
	}
}

func TestRestore_RefusesSpliceVersionMismatch(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.3", registry.StatusStopped)
	installFake(t, &fakeArchiver{})
	dst := filepath.Join(t.TempDir(), "a.tgz")
	dump := []byte("dump")
	writeArchive(t, dst, validHeader("demo", "0.6.4", dump), stateFor(t, "demo", "0.6.4"), dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError (mismatch without --force)", code)
	}
	out.Reset()
	errBuf.Reset()
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, true); code != exitcode.ExitSuccess {
		t.Fatalf("force restore code=%d stderr=%q", code, errBuf.String())
	}
}

func TestRestore_ComparesTheLocalNetConfigFile(t *testing.T) {
	topology := func(digest string) *registry.Topology { return &registry.Topology{ConfigDigest: digest} }
	for name, tc := range map[string]struct {
		instance, snapshot *registry.Topology
		want               int
	}{
		"same file":                 {topology("a"), topology("a"), exitcode.ExitSuccess},
		"another file":              {topology("a"), topology("b"), exitcode.ExitUserError},
		"snapshot without a file":   {topology("a"), nil, exitcode.ExitUserError},
		"instance without a file":   {nil, topology("a"), exitcode.ExitUserError},
		"neither comes from a file": {nil, nil, exitcode.ExitSuccess},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			installFake(t, &fakeArchiver{})
			existing := stateFor(t, "demo", "0.10.4")
			existing.Topology = tc.instance
			existing.DataDir = "/here/demo"
			if err := registry.Write(existing); err != nil {
				t.Fatal(err)
			}
			embedded := stateFor(t, "demo", "0.10.4")
			embedded.Topology = tc.snapshot
			embedded.DataDir = "/elsewhere/demo"
			dst, dump := filepath.Join(t.TempDir(), "a.tgz"), []byte("dump")
			writeArchive(t, dst, validHeader("demo", "0.10.4", dump), embedded, dump)
			var out, errBuf bytes.Buffer
			if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, true); code != tc.want {
				t.Errorf("restore = %d, want %d\n%s", code, tc.want, errBuf.String())
			}
			if after, err := registry.Read("demo"); err != nil || after.DataDir != "/here/demo" {
				t.Errorf("state after restore = %+v, %v; want the data folder of this instance", after, err)
			}
		})
	}
}

func TestRestore_RefusesIfContainersRunning(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	installFake(t, &fakeArchiver{Running: true})
	dst := filepath.Join(t.TempDir(), "a.tgz")
	dump := []byte("dump")
	writeArchive(t, dst, validHeader("demo", "0.6.4", dump), stateFor(t, "demo", "0.6.4"), dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitUserError {
		t.Fatalf("code=%d want ExitUserError", code)
	}
	if !strings.Contains(errBuf.String(), "running containers") {
		t.Errorf("stderr=%q", errBuf.String())
	}
}

func TestRestore_VerifiesContentSHA(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	installFake(t, &fakeArchiver{})
	dst := filepath.Join(t.TempDir(), "tamper.tgz")
	dump := []byte("the real dump bytes")
	h := validHeader("demo", "0.6.4", dump)
	h.Database.ContentSHA = "sha256:deadbeef"
	writeArchive(t, dst, h, stateFor(t, "demo", "0.6.4"), dump)

	var out, errBuf bytes.Buffer
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "demo", dst, false); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("code=%d want ExitRuntimeFailure (SHA mismatch)", code)
	}
	if !strings.Contains(errBuf.String(), "SHA mismatch") {
		t.Errorf("stderr=%q", errBuf.String())
	}
}

func TestRestore_CrossNameRewritesProject(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusRunning)
	dump := []byte("-- dump\n")
	installFake(t, &fakeArchiver{Dump: dump, DBCount: 2})
	dst := filepath.Join(t.TempDir(), "demo.tgz")
	var out, errBuf bytes.Buffer
	if code := runSnapshot(context.Background(), &out, &errBuf, registryDeps(), "demo", dst); code != exitcode.ExitSuccess {
		t.Fatalf("snapshot code=%d stderr=%q", code, errBuf.String())
	}

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "clone", "0.6.4", registry.StatusStopped)
	fa2 := &fakeArchiver{}
	installFake(t, fa2)
	out.Reset()
	errBuf.Reset()
	if code := runRestore(context.Background(), &out, &errBuf, registryDeps(), "clone", dst, false); code != exitcode.ExitSuccess {
		t.Fatalf("restore code=%d stderr=%q", code, errBuf.String())
	}
	if fa2.RestoredVolume != "canton-clone_postgres" {
		t.Errorf("cross-name restore volume = %q, want canton-clone_postgres", fa2.RestoredVolume)
	}
	if !strings.Contains(errBuf.String(), "original instance name was \"demo\"") {
		t.Errorf("cross-name restore should warn, stderr=%q", errBuf.String())
	}
	got, err := registry.Read("clone")
	if err != nil {
		t.Fatalf("clone not registered: %v", err)
	}
	if got.ComposeProject != "canton-clone" || got.ContainerPrefix != "clone-" {
		t.Errorf("cross-name fields not rewritten: %+v", got)
	}
}

func TestNonIgnorableRestoreErrors(t *testing.T) {
	stderr := strings.Join([]string{
		`ERROR:  role "cnadmin" already exists`,
		`ERROR:  current user cannot be dropped`,
		`psql:dump.sql:42: ERROR:  relation "foo" already exists`,
		`some informational line`,
		`FATAL:  out of disk`,
	}, "\n")
	bad := nonIgnorableRestoreErrors(stderr, "cnadmin")
	if len(bad) != 2 {
		t.Fatalf("got %d non-ignorable errors, want 2: %v", len(bad), bad)
	}
	if !strings.Contains(bad[0], "relation") || !strings.Contains(bad[1], "out of disk") {
		t.Errorf("wrong errors surfaced: %v", bad)
	}
}

func TestValidArchiveDumpPath(t *testing.T) {
	good := []string{archiveDumpName}
	bad := []string{"", "database/../etc/passwd", "database/dumpall.sql/x", "volumes/x.tar", "dumpall.sql", "./database/dumpall.sql"}
	for _, g := range good {
		if !validArchiveDumpPath(g) {
			t.Errorf("validArchiveDumpPath(%q) = false, want true", g)
		}
	}
	for _, b := range bad {
		if validArchiveDumpPath(b) {
			t.Errorf("validArchiveDumpPath(%q) = true, want false", b)
		}
	}
}

func TestCappedWriter_EnforcesCeiling(t *testing.T) {
	var sink bytes.Buffer
	cw := newCappedWriter(&sink, 4)
	if _, err := cw.Write([]byte("abc")); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if _, err := cw.Write([]byte("de")); err == nil {
		t.Fatal("write past ceiling should error")
	}
	if !cw.exceeded {
		t.Error("exceeded flag not set")
	}
}

func TestAvailableDiskBytes_NonZero(t *testing.T) {
	avail, err := availableDiskBytes(t.TempDir())
	if err != nil {
		t.Skipf("statfs unsupported: %v", err)
	}
	if avail == 0 {
		t.Error("availableDiskBytes returned 0 for a real temp dir")
	}
}

func TestParseDfAvailableKB(t *testing.T) {
	out := "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/x 100 40 60 40% /probe\n"
	got, err := parseDfAvailableKB(out)
	if err != nil {
		t.Fatal(err)
	}
	if got != 60*1024 {
		t.Errorf("got %d, want %d", got, 60*1024)
	}
}

func TestSnapshotUsesLiveStatus(t *testing.T) {
	for _, tc := range []struct {
		name        string
		saved, live registry.Status
		probeErr    error
		want        int
	}{
		{"running but saved partial", registry.StatusPartial, registry.StatusRunning, nil, exitcode.ExitSuccess},
		{"stopped but saved running", registry.StatusRunning, registry.StatusStopped, nil, exitcode.ExitUserError},
		{"docker cannot be checked", registry.StatusRunning, "", errors.New("daemon down"), exitcode.ExitRuntimeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			seedInstance(t, "demo", "0.6.4", tc.saved)
			installFake(t, &fakeArchiver{Dump: []byte("-- dump\n"), DBCount: 1})
			deps := registryDeps()
			deps.LiveState = func(_ context.Context, name string) (*registry.State, error) {
				s, err := registry.Read(name)
				if err != nil || tc.probeErr != nil {
					return nil, errors.Join(err, tc.probeErr)
				}
				s.Status = tc.live
				return s, nil
			}
			var out, errw bytes.Buffer
			if code := runSnapshot(context.Background(), &out, &errw, deps, "demo", filepath.Join(t.TempDir(), "s.tgz")); code != tc.want {
				t.Fatalf("exit = %d, want %d; stderr=%s", code, tc.want, errw.String())
			}
		})
	}
}
