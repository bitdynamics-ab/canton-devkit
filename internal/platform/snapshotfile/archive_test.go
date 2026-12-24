package snapshotfile

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const testDump = "-- pg_dumpall\n"

func writeArchive(t *testing.T, header types.Snapshot, state *registry.State) string {
	t.Helper()
	dir := t.TempDir()
	dump := filepath.Join(dir, "dump.sql")
	if err := os.WriteFile(dump, []byte(testDump), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "snap.tgz")
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(f, header, state, dump, int64(len(testDump))); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return dst
}

func testHeader(schema int) types.Snapshot {
	return types.Snapshot{
		SchemaVersion: schema, Instance: "demo", SpliceVersion: "0.10.6",
		Database: &types.SnapshotDatabase{PostgresImage: "postgres:18"},
	}
}

func TestOpen_ReadsWhatWriteWrote(t *testing.T) {
	header := testHeader(SchemaVersion)
	header.Identity = "ci-main"
	r, err := Open(Source{Path: writeArchive(t, header, registry.NewState("demo", "0.10.6"))})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Header.Identity != "ci-main" || r.Header.SchemaVersion != SchemaVersion {
		t.Errorf("header = %+v", r.Header)
	}
	state, err := r.State()
	if err != nil || state.Name != "demo" {
		t.Fatalf("state = %+v, %v", state, err)
	}
	dump, err := r.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(dump); err != nil || string(body) != testDump {
		t.Errorf("dump = %q, %v", body, err)
	}
	if err := dump.Verify(); err != nil {
		t.Error(err)
	}
}

func TestDump_VerifyReadsTheRestOfTheDump(t *testing.T) {
	for sum, wantErr := range map[string]bool{
		"sha256:deadbeef": true,
		"":                false,
	} {
		header := testHeader(SchemaVersion)
		header.Database.ContentSHA = sum
		r, err := Open(Source{Path: writeArchive(t, header, registry.NewState("demo", "0.10.6"))})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if _, err := r.State(); err != nil {
			t.Fatal(err)
		}
		dump, err := r.Dump()
		if err != nil {
			t.Fatal(err)
		}
		if err := dump.Verify(); (err != nil) != wantErr || (wantErr && !strings.Contains(err.Error(), "dump SHA mismatch")) {
			t.Errorf("content_sha %q: err = %v", sum, err)
		}
	}
}

func TestCheck_ReadsTheWholeArchive(t *testing.T) {
	noise := make([]byte, 64<<10)
	_, _ = rand.New(rand.NewSource(1)).Read(noise)
	sum := sha256.Sum256(noise)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		sum    string
		empty  bool
		damage func([]byte) []byte
		want   error
		says   string
	}{
		{name: "whole"},
		{name: "cut in the dump", damage: func(b []byte) []byte { return b[:len(b)/2] }, want: io.ErrUnexpectedEOF},
		{name: "cut after the dump", damage: func(b []byte) []byte { return b[:len(b)-4] }, want: io.ErrUnexpectedEOF},
		{name: "a damaged byte", damage: func(b []byte) []byte { b[len(b)-5]++; return b }, want: gzip.ErrChecksum},
		{name: "a dump with another checksum", sum: "sha256:00", says: "dump SHA mismatch: archive reports sha256:00, computed sha256:"},
		{name: "an empty dump", empty: true, sum: "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", want: errEmptyDump},
		{name: "interrupted", ctx: cancelled, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header, body := testHeader(SchemaVersion), noise
			header.Database.ContentSHA = cmp.Or(tc.sum, "sha256:"+hex.EncodeToString(sum[:]))
			if tc.empty {
				body = nil
			}
			dir := t.TempDir()
			dump, src := filepath.Join(dir, "dump.sql"), filepath.Join(dir, "snap.tgz")
			if err := os.WriteFile(dump, body, 0o600); err != nil {
				t.Fatal(err)
			}
			var archive bytes.Buffer
			if err := Write(&archive, header, registry.NewState("demo", "0.10.6"), dump, int64(len(body))); err != nil {
				t.Fatal(err)
			}
			written := archive.Bytes()
			if tc.damage != nil {
				written = tc.damage(written)
			}
			if err := os.WriteFile(src, written, 0o600); err != nil {
				t.Fatal(err)
			}
			err := Check(cmp.Or(tc.ctx, context.Background()), Source{Path: src})
			switch {
			case tc.says != "":
				if err == nil || !strings.HasPrefix(err.Error(), tc.says) {
					t.Errorf("err = %v, want %s", err, tc.says)
				}
			case !errors.Is(err, tc.want):
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReader_RefusesOtherEntriesThanWriteWrites(t *testing.T) {
	encode := func(v any) string {
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	header, state := encode(testHeader(SchemaVersion)), encode(registry.NewState("demo", "0.10.6"))
	lab := labState(t)
	configHeader, configState := encode(testHeader(ConfigSchemaVersion)), encode(lab)
	yaml, plan := labFile(t, lab, configName), labFile(t, lab, planName)
	type entry struct{ name, body string }
	for _, tc := range []struct {
		name    string
		entries []entry
		want    string
	}{
		{"state before the header", []entry{{stateName, state}, {headerName, header}, {dumpName, testDump}},
			`archive does not start with snapshot.json (got "state.json")`},
		{"dump before the state", []entry{{headerName, header}, {dumpName, testDump}, {stateName, state}},
			`archive second entry must be state.json (got "database/dumpall.sql")`},
		{"state in the parent directory", []entry{{headerName, header}, {"../state.json", state}, {dumpName, testDump}},
			`archive second entry must be state.json (got "../state.json")`},
		{"state at an absolute path", []entry{{headerName, header}, {"/etc/state.json", state}, {dumpName, testDump}},
			`archive second entry must be state.json (got "/etc/state.json")`},
		{"no state", []entry{{headerName, header}}, "read state entry: EOF"},
		{"a second state for the dump", []entry{{headerName, header}, {stateName, state}, {stateName, state}},
			`archive third entry must be database/dumpall.sql (got "state.json")`},
		{"dump outside the archive", []entry{{headerName, header}, {stateName, state}, {"database/../../dumpall.sql", testDump}},
			`archive third entry must be database/dumpall.sql (got "database/../../dumpall.sql")`},
		{"no dump", []entry{{headerName, header}, {stateName, state}}, "read dump entry: EOF"},
		{"a LocalNet config without a record of one", []entry{{headerName, configHeader}, {stateName, state}, {configName, yaml}, {planName, plan}, {dumpName, testDump}},
			`archive third entry must be database/dumpall.sql (got "localnetconfig/localnet.yaml")`},
		{"a record of a LocalNet config without the file", []entry{{headerName, configHeader}, {stateName, configState}, {dumpName, testDump}},
			`archive third entry must be localnetconfig/localnet.yaml (got "database/dumpall.sql")`},
		{"no plan", []entry{{headerName, configHeader}, {stateName, configState}, {configName, yaml}, {dumpName, testDump}},
			`archive fourth entry must be localnetconfig/plan.json (got "database/dumpall.sql")`},
		{"a plan of another DevKit", []entry{{headerName, configHeader}, {stateName, configState}, {configName, yaml}, {planName, `{"schema_version":2}`}, {dumpName, testDump}},
			"the plan in the snapshot cannot be used: plan.json has schema version 2; this DevKit reads version 1"},
		{"a second plan for the dump", []entry{{headerName, configHeader}, {stateName, configState}, {configName, yaml}, {planName, plan}, {planName, plan}},
			`archive fifth entry must be database/dumpall.sql (got "localnetconfig/plan.json")`},
		{"a LocalNet config over the limit", []entry{{headerName, configHeader}, {stateName, configState}, {configName, strings.Repeat("#", maxConfigEntry+1)}},
			"localnetconfig/localnet.yaml oversized: 4194305 bytes"},
		{"a record of a LocalNet config from before archives held the file", []entry{{headerName, header}, {stateName, configState}, {dumpName, testDump}},
			"the snapshot is of an instance created from a LocalNet config, but the archive does not hold the file; take the snapshot again with this DevKit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "snap.tgz")
			f, err := os.Create(src)
			if err != nil {
				t.Fatal(err)
			}
			gz := gzip.NewWriter(f)
			tw := tar.NewWriter(gz)
			for _, e := range tc.entries {
				if err := writeTarEntry(tw, e.name, []byte(e.body)); err != nil {
					t.Fatal(err)
				}
			}
			for _, c := range []io.Closer{tw, gz, f} {
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if err := readAll(src); err == nil || err.Error() != tc.want {
				t.Errorf("err = %v, want %s", err, tc.want)
			}
		})
	}
}

func readAll(src string) error {
	r, err := Open(Source{Path: src})
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err := r.State(); err != nil {
		return err
	}
	_, err = r.Dump()
	return err
}

func TestOpen_ChecksTheHeaderSchema(t *testing.T) {
	for schema := 2; schema <= SchemaVersion; schema++ {
		r, err := Open(Source{Path: writeArchive(t, testHeader(schema), registry.NewState("demo", "0.10.6"))})
		if err != nil {
			t.Errorf("schema %d: %v", schema, err)
			continue
		}
		r.Close()
	}
	_, err := Open(Source{Path: writeArchive(t, testHeader(ConfigSchemaVersion+1), registry.NewState("demo", "0.10.6"))})
	if err == nil || err.Error() != "snapshot schema_version 6 is newer than this DevKit's 5 — upgrade" {
		t.Errorf("newer header: err = %v", err)
	}
}

func TestValidDumpPath(t *testing.T) {
	good := []string{dumpName}
	bad := []string{"", "database/../etc/passwd", "database/dumpall.sql/x", "volumes/x.tar", "dumpall.sql", "./database/dumpall.sql"}
	for _, g := range good {
		if !validDumpPath(g) {
			t.Errorf("validDumpPath(%q) = false, want true", g)
		}
	}
	for _, b := range bad {
		if validDumpPath(b) {
			t.Errorf("validDumpPath(%q) = true, want false", b)
		}
	}
}
