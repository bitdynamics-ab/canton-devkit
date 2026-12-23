package registry

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func useTmpRoot(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", tmp)
	return tmp
}

func TestWriteAndRead(t *testing.T) {
	useTmpRoot(t)

	in := NewState("alice", "0.6.4")
	in.ComposeProject = "canton-alice"
	in.ComposeFiles = []string{"/abs/compose.yaml"}
	in.DockerNetwork = "alice"
	in.Ports = map[string]int{"app_user_ui": 2000}
	in.Status = StatusRunning

	if err := Write(in); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := Read("alice")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.Name != "alice" || got.SpliceVersion != "0.6.4" {
		t.Errorf("round-trip mismatch: %+v", got)
	}
	if got.Ports["app_user_ui"] != 2000 {
		t.Errorf("ports lost: %v", got.Ports)
	}
	if got.Status != StatusRunning {
		t.Errorf("status lost: %q", got.Status)
	}
}

func TestReadWithDataDir_NamesTheFolderWhereTheRecordIs(t *testing.T) {
	useTmpRoot(t)
	in := NewState("moved", "0.10.2")
	in.DataDir = "/before/moved"
	if err := Write(in); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadWithDataDir("moved"); err != nil || got.DataDir != DataDirFor("moved") {
		t.Errorf("%+v, %v", got, err)
	}
	if _, err := ReadWithDataDir("gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing record: %v", err)
	}
}

func TestReadMissing(t *testing.T) {
	useTmpRoot(t)
	_, err := Read("ghost")
	if err != ErrNotFound {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestStatePerms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode semantics differ on Windows")
	}
	useTmpRoot(t)
	if err := Write(NewState("alice", "0.6.4")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(PathFor("alice"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("state.json mode = %o, want 0600 (JWTs land here)", info.Mode().Perm())
	}
}

func TestAtomicWriteSurvivesPanicBeforeRename(t *testing.T) {
	useTmpRoot(t)

	if err := Write(NewState("alice", "0.6.4")); err != nil {
		t.Fatal(err)
	}
	originalBytes, err := os.ReadFile(PathFor("alice"))
	if err != nil {
		t.Fatal(err)
	}

	forceFailBeforeRename = func() { panic("simulated crash") }
	defer func() { forceFailBeforeRename = nil }()

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic from forceFailBeforeRename, got none")
			}
		}()
		_ = Write(NewState("alice", "0.6.5-attempted-crash"))
	}()

	currentBytes, err := os.ReadFile(PathFor("alice"))
	if err != nil {
		t.Fatalf("state.json gone after simulated crash: %v", err)
	}
	if string(currentBytes) != string(originalBytes) {
		t.Errorf("state.json changed despite simulated crash before rename:\n  was: %s\n  now: %s",
			originalBytes, currentBytes)
	}

	entries, err := os.ReadDir(DataDirFor("alice"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-state-") {
			t.Errorf("orphan temp file leaked after simulated crash: %s", e.Name())
		}
	}

	forceFailBeforeRename = nil
	if err := Write(NewState("alice", "0.6.5")); err != nil {
		t.Fatalf("re-Write after recovery: %v", err)
	}
	got, err := Read("alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.SpliceVersion != "0.6.5" {
		t.Errorf("recovered write didn't take effect: %s", got.SpliceVersion)
	}
}

func TestAtomicWrite_NoOrphanTempOnFirstWriteCrash(t *testing.T) {
	useTmpRoot(t)

	forceFailBeforeRename = func() { panic("simulated crash") }
	defer func() { forceFailBeforeRename = nil }()

	func() {
		defer func() { _ = recover() }()
		_ = Write(NewState("alice", "0.6.4"))
	}()

	if _, err := os.Stat(PathFor("alice")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("state.json should not exist after crashed first write, got err=%v", err)
	}
	entries, _ := os.ReadDir(DataDirFor("alice"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-state-") {
			t.Errorf("orphan temp file leaked: %s", e.Name())
		}
	}
}

func TestAtomicWriteFsyncsBeforeRename(t *testing.T) {
	useTmpRoot(t)

	want := NewState("durable", "0.6.4")
	want.Ports = map[string]int{"app_user_ui": 2001}
	if err := Write(want); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := Read("durable")
	if err != nil {
		t.Fatalf("Read after durable write: %v", err)
	}
	if got.Ports["app_user_ui"] != 2001 {
		t.Errorf("durable write lost ports: %v", got.Ports)
	}

	entries, err := os.ReadDir(DataDirFor("durable"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-state-") {
			t.Errorf("staging temp file leaked after durable write: %s", e.Name())
		}
	}

	if err := fsyncDir(DataDirFor("durable")); err != nil {
		t.Errorf("fsyncDir on a real directory failed: %v", err)
	}
}

func TestRejectsFutureSchema(t *testing.T) {
	useTmpRoot(t)
	if err := os.MkdirAll(DataDirFor("alice"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PathFor("alice"),
		[]byte(`{"schema_version": 999, "name": "alice"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Read("alice")
	if !errors.Is(err, ErrNewerSchema) || !strings.HasSuffix(err.Error(), "schema_version 999 newer than this DevKit's 2 — please upgrade canton-devkit") {
		t.Errorf("expected newer-schema rejection, got %v", err)
	}
}

func TestDeleteIsIdempotent(t *testing.T) {
	useTmpRoot(t)
	if err := Delete("ghost"); err != nil {
		t.Errorf("delete missing should be ok: %v", err)
	}
	if err := Write(NewState("alice", "0.6.4")); err != nil {
		t.Fatal(err)
	}
	if err := Delete("alice"); err != nil {
		t.Fatal(err)
	}
	if err := Delete("alice"); err != nil {
		t.Errorf("second delete should be no-op: %v", err)
	}
	if _, err := Read("alice"); err != ErrNotFound {
		t.Errorf("after delete: want ErrNotFound, got %v", err)
	}
}

func TestIndexTracksMultipleInstances(t *testing.T) {
	useTmpRoot(t)

	for _, n := range []string{"charlie", "alice", "bob"} {
		s := NewState(n, "0.6.4")
		s.Status = StatusRunning
		if err := Write(s); err != nil {
			t.Fatal(err)
		}
	}

	idx, err := ReadIndex()
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != 3 {
		t.Fatalf("want 3 entries, got %d", len(idx.Entries))
	}
	want := []string{"alice", "bob", "charlie"}
	for i, w := range want {
		if idx.Entries[i].Name != w {
			t.Errorf("entry[%d] = %q, want %q (entries should be sorted)", i, idx.Entries[i].Name, w)
		}
	}

	if err := Delete("bob"); err != nil {
		t.Fatal(err)
	}
	idx2, _ := ReadIndex()
	if len(idx2.Entries) != 2 {
		t.Errorf("after delete: want 2, got %d", len(idx2.Entries))
	}
	for _, e := range idx2.Entries {
		if e.Name == "bob" {
			t.Errorf("bob still in index after Delete")
		}
	}
}

func TestLockExcludesConcurrentOps(t *testing.T) {
	useTmpRoot(t)

	rel1, err := Lock("alice")
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}

	_, err = Lock("alice")
	if !errors.Is(err, ErrBusy) || !strings.HasPrefix(err.Error(), `instance "alice" is busy (another canton-devkit op holds the lock at `) {
		t.Errorf("second lock: %v", err)
	}

	rel1()

	rel2, err := Lock("alice")
	if err != nil {
		t.Errorf("after release: %v", err)
	}
	rel2()
}

func TestHeld_SeesAnOperationAndNotAnotherProbe(t *testing.T) {
	useTmpRoot(t)
	if Held("alice") || Held("Not A Name") {
		t.Error("an instance that nobody locked is held")
	}
	release, err := Lock("alice")
	if err != nil {
		t.Fatal(err)
	}
	if !Held("alice") {
		t.Error("a locked instance is not held")
	}
	release()

	probe, err := openLockFile(LockPathFor("alice"))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.close()
	if err := probe.try(lockShared); err != nil {
		t.Fatal(err)
	}
	if Held("alice") {
		t.Error("a probe counts as an operation")
	}
}

func TestLock_WaitsForAProbeButNotForAnOperation(t *testing.T) {
	useTmpRoot(t)
	release, err := Lock("alice")
	if err != nil {
		t.Fatal(err)
	}
	release()
	probe, err := openLockFile(LockPathFor("alice"))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.close()
	if err := probe.try(lockShared); err != nil {
		t.Fatal(err)
	}
	if _, err := Lock("alice"); !errors.Is(err, ErrBusy) {
		t.Errorf("lock under a probe that never ends = %v", err)
	}

	locked := make(chan error, 1)
	go func() {
		release, err := Lock("alice")
		if err == nil {
			release()
		}
		locked <- err
	}()
	time.Sleep(4 * probePause)
	probe.unlock()
	if err := <-locked; err != nil {
		t.Errorf("lock after the probe = %v", err)
	}
}

func TestDeleteWhileLockedSucceeds(t *testing.T) {
	useTmpRoot(t)

	if err := Write(NewState("alice", "0.6.4")); err != nil {
		t.Fatal(err)
	}

	release, err := Lock("alice")
	if err != nil {
		t.Fatalf("lock: %v", err)
	}

	if err := Delete("alice"); err != nil {
		release()
		t.Fatalf("Delete while holding lock: %v", err)
	}
	if _, err := Read("alice"); err != ErrNotFound {
		release()
		t.Fatalf("after Delete: want ErrNotFound, got %v", err)
	}

	release()

	release2, err := Lock("alice")
	if err != nil {
		t.Fatalf("re-lock after Delete+release: %v", err)
	}
	release2()
}

func TestConcurrentWritesDifferentInstancesAllSucceed(t *testing.T) {
	useTmpRoot(t)

	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			s := NewState(n, "0.6.4")
			s.Status = StatusRunning
			if err := Write(s); err != nil {
				t.Errorf("write %s: %v", n, err)
			}
		}(name)
	}
	wg.Wait()

	idx, err := ReadIndex()
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != 5 {
		t.Errorf("want 5 entries, got %d: %v", len(idx.Entries), idx.Entries)
	}
}

func TestValidateName_RejectsUnsafeNames(t *testing.T) {
	cases := []struct {
		name string
		why  string
	}{
		{"", "empty"},
		{".", "current-dir literal"},
		{"..", "parent-dir literal"},
		{"../x", "parent-dir traversal"},
		{"../../etc/passwd", "deep traversal"},
		{"/tmp/x", "absolute unix"},
		{"a/b", "embedded forward slash"},
		{`a\b`, "embedded backslash (Windows separator)"},
		{".hidden", "leading dot (would land in Root/.hidden, valid-ish but excluded for clarity)"},
		{"-flag", "leading hyphen (could be parsed as a flag in tooling)"},
		{"name with spaces", "spaces"},
		{"name\nwithnewline", "control character"},
		{"name\x00null", "NUL byte"},
		{"name\twith tab", "tab"},
		{"日本語", "non-ASCII (we keep the regex ASCII-only for cross-OS path safety)"},
		{"a;b", "shell metachar"},
		{"a$b", "shell metachar"},
		{`a"b`, "shell metachar"},
		{"MyStack", "uppercase rejected (not DNS-label)"},
		{"my_stack", "underscore rejected (not DNS-label)"},
		{"name-", "trailing hyphen (not DNS-label)"},
		{"_leading", "leading underscore (not DNS-label)"},
		{strings.Repeat("a", 64), "over 63-char DNS-label length"},
	}
	for _, c := range cases {
		t.Run(c.why, func(t *testing.T) {
			err := ValidateName(c.name)
			if err == nil {
				t.Errorf("ValidateName(%q) accepted but should reject (%s)", c.name, c.why)
				return
			}
			if !errors.Is(err, ErrInvalidName) {
				t.Errorf("ValidateName(%q) returned %v, expected wrapped ErrInvalidName", c.name, err)
			}
		})
	}
}

func TestValidateName_AcceptsRealisticNames(t *testing.T) {
	good := []string{
		"alice",
		"diag",
		"ci-1",
		"ci-local",
		"my-stack",
		"dev2",
		"a",
		"1",
		strings.Repeat("a", 63),
	}
	for _, name := range good {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) rejected but should accept: %v", name, err)
		}
	}
}

func TestDelete_CannotEscapeRegistryRoot(t *testing.T) {
	registryRoot := t.TempDir()
	t.Setenv("CANTON_DEVKIT_REGISTRY", registryRoot)

	parentDir := filepath.Dir(registryRoot)
	sentinel := filepath.Join(parentDir, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("must-not-be-deleted"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(sentinel) }()

	hostileNames := []string{
		"../sentinel.txt",
		"..",
		"../../",
		"/" + filepath.Base(sentinel),
	}
	for _, n := range hostileNames {
		t.Run(n, func(t *testing.T) {
			err := Delete(n)
			if err == nil {
				t.Errorf("Delete(%q) returned nil — security bug, would have called RemoveAll outside root", n)
			}
			if !errors.Is(err, ErrInvalidName) {
				t.Errorf("Delete(%q) returned %v, expected wrapped ErrInvalidName", n, err)
			}
		})
	}

	if _, err := os.Stat(sentinel); err != nil {
		t.Errorf("sentinel was removed despite validation — %v", err)
	}
}
