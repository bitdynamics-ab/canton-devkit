package snapshotfile

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func fakeDocker(t *testing.T, script string) (dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script")
	}
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_DIR", dir)
	return dir
}

func loadTestDump(dump io.Reader) error {
	return loadDump(context.Background(), "ci-2-postgres", "cnadmin", dump, "pg_isready", "-U", "cnadmin")
}

func TestLoadDump_PipesTheDumpOnceTheServerAnswers(t *testing.T) {
	dir := fakeDocker(t, `echo "$*" >> "$FAKE_DOCKER_DIR/calls"
case "$*" in *psql*) cat > "$FAKE_DOCKER_DIR/stdin" ;; esac
`)
	if err := loadTestDump(strings.NewReader(testDump)); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "exec ci-2-postgres pg_isready -U cnadmin\n" +
		"exec ci-2-postgres psql -U cnadmin -d postgres -c SELECT 1\n" +
		"exec ci-2-postgres psql -U cnadmin -d template1 -c SELECT 1\n" +
		"exec -i ci-2-postgres psql -U cnadmin -d postgres -v ON_ERROR_STOP=0\n"; string(calls) != want {
		t.Errorf("docker calls:\n%swant:\n%s", calls, want)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "stdin")); err != nil || string(got) != testDump {
		t.Errorf("psql read %q, %v", got, err)
	}
}

func TestRestoreInto_DropsTheDatabasesTheVolumeHoldsOnceTheDumpCanBeRead(t *testing.T) {
	const drop = `SELECT format('DROP DATABASE %I', datname) FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres' \gexec` + "\n"
	unreadable := errors.New("record that the load started: disk full")
	for _, tc := range []struct {
		name string
		dump io.Reader
		want string
		err  error
	}{
		{name: "a dump", dump: iotest.OneByteReader(strings.NewReader(testDump)), want: drop + testDump},
		{name: "a dump that cannot be read", dump: iotest.ErrReader(unreadable), err: unreadable},
		{name: "an empty dump", dump: strings.NewReader(""), err: errEmptyDump},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeDocker(t, `case "$*" in "exec -i"*) cat > "$FAKE_DOCKER_DIR/stdin" ;; esac
`)
			err := (DockerArchiver{}).RestoreInto(context.Background(), "postgres:18", "canton-lab_postgres", DataMountMajor18, "cnadmin", tc.dump)
			if !errors.Is(err, tc.err) {
				t.Errorf("err = %v, want %v", err, tc.err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "stdin")); err != nil || string(got) != tc.want {
				t.Errorf("psql read %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestRestoreInto_RemovesItsContainerWhenItIsInterrupted(t *testing.T) {
	for _, during := range []string{"run -d", "exec dpm-restore-pg-canton-lab_postgres pg_isready", "exec -i"} {
		t.Run(during, func(t *testing.T) {
			t.Setenv("HANG_IN", during)
			dir := fakeDocker(t, `echo "$*" >> "$FAKE_DOCKER_DIR/calls"
case "$*" in "$HANG_IN"*) exec sleep 30 ;; esac
`)
			calls := func() string {
				body, _ := os.ReadFile(filepath.Join(dir, "calls"))
				return string(body)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- (DockerArchiver{}).RestoreInto(ctx, "postgres:18", "canton-lab_postgres", DataMountMajor18, "cnadmin", strings.NewReader(testDump))
			}()
			for !strings.Contains(calls(), during) {
				select {
				case err := <-done:
					t.Fatalf("ended before the interruption: %v\n%s", err, calls())
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			if err := <-done; err == nil {
				t.Error("an interrupted load succeeded")
			}
			if got := calls(); !strings.HasSuffix(got, "\nrm -f dpm-restore-pg-canton-lab_postgres\n") {
				t.Errorf("docker calls:\n%s", got)
			}
		})
	}
}

func TestRemoveLoaders(t *testing.T) {
	const list = "ps -a --format {{.Names}} --filter name=^/?dpm-restore-pg-canton-lab_\n"
	for _, tc := range []struct {
		name, script string
		calls        string
		left         []string
		err          string
	}{
		{name: "none", calls: list},
		{name: "one", script: `case "$1" in ps) echo dpm-restore-pg-canton-lab_postgres ;; esac`,
			calls: list + "rm -f dpm-restore-pg-canton-lab_postgres\n"},
		{name: "one that stays", script: `[ "$1" = ps ] && { echo dpm-restore-pg-canton-lab_postgres; exit 0; }; echo device busy >&2; exit 1`,
			calls: list + "rm -f dpm-restore-pg-canton-lab_postgres\n", left: []string{"dpm-restore-pg-canton-lab_postgres"},
			err: "remove dpm-restore-pg-canton-lab_postgres, which an interrupted restore left running on the database: exit status 1: device busy"},
		{name: "no Docker", script: "exit 1", calls: list, err: "look for the Postgres of an interrupted restore: docker ps: exit status 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeDocker(t, `echo "$*" >> "$FAKE_DOCKER_DIR/calls"`+"\n"+tc.script+"\n")
			left, err := RemoveLoaders(context.Background(), "canton-lab")
			if !slices.Equal(left, tc.left) || (err == nil) != (tc.err == "") || err != nil && err.Error() != tc.err {
				t.Errorf("left %v, err = %v", left, err)
			}
			if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(calls) != tc.calls {
				t.Errorf("docker calls:\n%s%v\nwant:\n%s", calls, err, tc.calls)
			}
		})
	}
}

func TestLoadDump_RebuildsASystemDatabaseThatAnInterruptedRestoreLeftUnusable(t *testing.T) {
	for _, tc := range []struct{ broken, via string }{{"postgres", "template1"}, {"template1", "postgres"}} {
		t.Run(tc.broken, func(t *testing.T) {
			t.Setenv("BROKEN", tc.broken)
			dir := fakeDocker(t, `echo "$*" >> "$FAKE_DOCKER_DIR/calls"
case "$*" in
*"CREATE DATABASE $BROKEN "*) touch "$FAKE_DOCKER_DIR/rebuilt" ;;
*"-d $BROKEN "*) [ -e "$FAKE_DOCKER_DIR/rebuilt" ] || { echo 'cannot connect to invalid database' >&2; exit 2; } ;;
esac
case "$*" in "exec -i"*) cat > /dev/null ;; esac
`)
			if err := loadTestDump(strings.NewReader(testDump)); err != nil {
				t.Fatal(err)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			if want := "exec ci-2-postgres psql -U cnadmin -d " + tc.via + " -v ON_ERROR_STOP=1" +
				" -c DROP DATABASE IF EXISTS " + tc.broken +
				" -c CREATE DATABASE " + tc.broken + " TEMPLATE template0\n"; strings.Count(string(calls), want) != 1 || strings.Count(string(calls), "CREATE DATABASE") != 1 {
				t.Errorf("docker calls:\n%swant once:\n%s", calls, want)
			}
		})
	}
}

func TestLoadDump_SaysWhyASystemDatabaseCannotBeRebuilt(t *testing.T) {
	fakeDocker(t, `case "$*" in *psql*) echo 'FATAL:  the database system is in recovery mode' >&2; exit 2 ;; esac
`)
	err := loadTestDump(strings.NewReader(testDump))
	if err == nil || !strings.Contains(err.Error(), "rebuild database postgres") || !strings.Contains(err.Error(), "in recovery mode") {
		t.Errorf("err = %v", err)
	}
}

func TestLoadDump_FailsOnAnErrorThatPsqlOnlyPrints(t *testing.T) {
	fakeDocker(t, `case "$*" in *psql*) cat > /dev/null; echo 'ERROR:  relation "foo" already exists' >&2 ;; esac
`)
	err := loadTestDump(strings.NewReader(testDump))
	if err == nil || !strings.Contains(err.Error(), `psql restore reported 1 error(s), e.g.: ERROR:  relation "foo" already exists`) {
		t.Errorf("err = %v", err)
	}
}

func TestLoadDump_FailsWhenTheDumpEndsEarly(t *testing.T) {
	fakeDocker(t, `case "$*" in *psql*) cat > /dev/null ;; esac
`)
	cut := io.MultiReader(strings.NewReader(testDump), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := loadTestDump(cut); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v", err)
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
		{"splice-0.10-postgres-18", splice010, "postgres:18.6-trixie", "canton-demo_postgres", DataMountMajor18, true},
		{"splice-0.8-postgres-14", splice08, "postgres:14.24-trixie", "canton-demo_postgres", DataMountLegacy, true},
		{"image-major-picks-between-two", both, "postgres:14", "canton-demo_postgres", DataMountLegacy, true},
		{"image-major-picks-root-on-18", both, "postgres:18", "3f9a0c", DataMountMajor18, true},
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
