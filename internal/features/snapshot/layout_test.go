package snapshot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/buildinfo"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	layoutDump = "-- pg_dumpall\nCREATE DATABASE participant;\n"

	layoutHeader = `{
  "schema_version": %d,
  "instance": "lab",
  "splice_version": "0.10.6",
  "created_at": "2026-12-24T08:00:00Z",
  "devkit_version": "1.4.0",
  "database": {
    "engine": "postgresql",
    "postgres_image": "postgres:18.6-trixie",
    "pg_data_mount": "/var/lib/postgresql",
    "user": "cnadmin",
    "volume_suffix": "postgres",
    "database_count": 2,
    "size_bytes": 43,
    "content_sha": "%s"
  },
  "identity": "ci-main",
  "fingerprint": "%s",
  "profiles": [
    "sv",
    "app-provider"
  ],
  "participants": [
    {
      "name": "app-provider",
      "participant_id": "participant::1220p"
    },
    {
      "name": "app-user",
      "participant_id": "participant::1220u"
    },
    {
      "name": "sv",
      "participant_id": "sv::1220s"
    }
  ],
  "synchronizers": [
    {
      "alias": "global",
      "id": "global-domain::1220aa"
    }
  ],%s
  "image_digests": {
    "canton": "sha256:c"
  }
}`

	layoutPackages = `
  "packages": [
    {
      "package": "assets",
      "dar": "assets-1.0.0",
      "main_package_id": "aaa"
    }
  ],`
)

type archiveEntry struct {
	name string
	body string
}

func entriesOf(t *testing.T, src string) []archiveEntry {
	t.Helper()
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var entries []archiveEntry
	for tr := tar.NewReader(gz); ; {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return entries
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Mode != 0o600 || hdr.Typeflag != tar.TypeReg {
			t.Errorf("%s has mode %o and type %c", hdr.Name, hdr.Mode, hdr.Typeflag)
		}
		entries = append(entries, archiveEntry{hdr.Name, string(body)})
	}
}

func writeEntries(t *testing.T, entries []archiveEntry) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "layout.tgz")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Size: int64(len(e.body)), Mode: 0o600}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	return src
}

func TestSnapshot_ArchiveLayout(t *testing.T) {
	configFiles := []string{"localnetconfig/localnet.yaml", "localnetconfig/plan.json"}
	for _, tc := range []struct {
		name     string
		seed     func(t *testing.T, name string, status registry.Status)
		schema   int
		packages string
		config   []string
	}{
		{"a plain instance", func(t *testing.T, name string, status registry.Status) {
			seedInstance(t, name, "0.10.6", status)
		}, 4, "", nil},
		{"an instance with a LocalNet config", seedConfigInstance, 5, layoutPackages, configFiles},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			t.Cleanup(func() { buildinfo.SetVersion("") })
			buildinfo.SetVersion("1.4.0")
			installFake(t, &fakeArchiver{Image: "postgres:18.6-trixie", Dump: []byte(layoutDump), DBCount: 2})
			tc.seed(t, "lab", registry.StatusRunning)
			s := readState(t, "lab")
			s.Identity, s.Profiles, s.ImageDigests = "ci-main", []string{"sv", "app-provider"}, map[string]string{"canton": "sha256:c"}
			if err := registry.Write(s); err != nil {
				t.Fatal(err)
			}
			src, _ := takeSnapshot(t, "lab")

			entries := entriesOf(t, src)
			var names []string
			for _, e := range entries {
				names = append(names, e.name)
			}
			if want := slices.Concat([]string{"snapshot.json", "state.json"}, tc.config, []string{"database/dumpall.sql"}); !slices.Equal(names, want) {
				t.Fatalf("entries %q, want %q", names, want)
			}
			created := regexp.MustCompile(`"created_at": "[^"]*"`)
			header := created.ReplaceAllString(entries[0].body, `"created_at": "2026-12-24T08:00:00Z"`)
			if want := fmt.Sprintf(layoutHeader, tc.schema, sha256Of([]byte(layoutDump)), readState(t, "lab").Topology.Fingerprint, tc.packages); header != want {
				t.Errorf("header\n%s\nwant\n%s", header, want)
			}
			if !strings.HasPrefix(entries[1].body, "{\n  \"schema_version\": 2,\n  \"name\": \"lab\",\n") {
				t.Errorf("state.json = %s", entries[1].body)
			}
			if dump := entries[len(entries)-1].body; dump != layoutDump {
				t.Errorf("dump = %q", dump)
			}
			for i, name := range tc.config {
				saved, err := os.ReadFile(configFile("lab", filepath.Base(name)))
				if err != nil {
					t.Fatal(err)
				}
				if got := entries[2+i].body; got != string(saved) {
					t.Errorf("%s = %q, want %q", name, got, saved)
				}
			}
		})
	}
}

func TestRestore_ReadsTheArchiveLayout(t *testing.T) {
	const (
		plan = `{"schema_version": 1, "devkit_version": "1.4.0", "plan": {"instance": "lab", "digest": "sha256:lab"}}`

		plainState  = `{"schema_version": 2, "name": "lab", "splice_version": "0.10.6", "topology": {"fingerprint": "sha256:f"}}`
		configState = `{"schema_version": 2, "name": "lab", "splice_version": "0.10.6",
  "topology": {"source": "/lab/localnet.yaml", "fingerprint": "sha256:f", "digest": "sha256:lab", "applied": "sha256:lab"}}`
	)
	for _, tc := range []struct {
		name     string
		schema   int
		packages string
		state    string
		config   []archiveEntry
	}{
		{"a plain instance", 4, "", plainState, nil},
		{"an instance with a LocalNet config", 5, layoutPackages, configState, []archiveEntry{
			{"localnetconfig/localnet.yaml", labYAML}, {"localnetconfig/plan.json", plan},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			header := fmt.Sprintf(layoutHeader, tc.schema, sha256Of([]byte(layoutDump)), "sha256:f", tc.packages)
			src := writeEntries(t, slices.Concat(
				[]archiveEntry{{"snapshot.json", header}, {"state.json", tc.state}}, tc.config,
				[]archiveEntry{{"database/dumpall.sql", layoutDump}}))
			fake := &fakeArchiver{}
			installFake(t, fake)
			seedInstance(t, "lab", "0.10.6", registry.StatusStopped)
			s := readState(t, "lab")
			s.Topology = registry.BuiltinTopology("0.10.6", nil, nil, nil)
			s.Topology.Fingerprint = "sha256:f"
			if err := registry.Write(s); err != nil {
				t.Fatal(err)
			}

			deps, given := capturingDeps()
			var out, errBuf bytes.Buffer
			if code := runRestore(t.Context(), &out, &errBuf, deps, "lab", src, false); code != exitcode.ExitSuccess {
				t.Fatalf("code = %d, stderr = %q", code, errBuf.String())
			}
			if string(fake.Restored) != layoutDump || fake.RestoredVolume != "canton-lab_postgres" || fake.RestoredMount != "/var/lib/postgresql" {
				t.Errorf("loaded %q into %s at %s", fake.Restored, fake.RestoredVolume, fake.RestoredMount)
			}
			if got := readState(t, "lab"); got.Identity != "ci-main" || got.Topology.Fingerprint != "sha256:f" {
				t.Errorf("identity %q, topology %+v", got.Identity, got.Topology)
			}
			got := given()
			if tc.config == nil {
				if got != nil {
					t.Errorf("config = %+v, want none", got)
				}
				return
			}
			if got == nil || string(got.YAML) != labYAML || string(got.Plan) != plan {
				t.Errorf("config = %+v", got)
			}
		})
	}
}

func TestRestore_AcceptsTheArchivesOfReleasedVersions(t *testing.T) {
	profiles := []string{"sv", "app-provider", "app-user", "swagger-ui"}
	for _, tc := range []struct {
		name          string
		schema, state int
	}{
		{"schema 2", 2, 1},
		{"schema 3", 3, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			src := writeEntries(t, []archiveEntry{
				{"snapshot.json", fmt.Sprintf(`{
  "schema_version": %d,
  "instance": "lab",
  "splice_version": "0.10.6",
  "created_at": "2026-12-01T08:00:00Z",
  "devkit_version": "0.19.3",
  "database": {
    "engine": "postgresql",
    "postgres_image": "postgres:14",
    "user": "cnadmin",
    "volume_suffix": "postgres",
    "database_count": 2,
    "size_bytes": 43,
    "content_sha": "%s"
  }
}`, tc.schema, sha256Of([]byte(layoutDump)))},
				{"state.json", fmt.Sprintf(`{"schema_version": %d, "name": "lab", "splice_version": "0.10.6",
  "profiles": ["sv", "app-provider", "app-user", "swagger-ui", "grafana"]}`, tc.state)},
				{"database/dumpall.sql", layoutDump},
			})
			fake := &fakeArchiver{}
			installFake(t, fake)
			seedInstance(t, "lab", "0.10.6", registry.StatusStopped)
			s := readState(t, "lab")
			s.Profiles, s.Topology = profiles, registry.BuiltinTopology("0.10.6", profiles, nil, nil)
			if err := registry.Write(s); err != nil {
				t.Fatal(err)
			}

			deps, given := capturingDeps()
			var out, errBuf bytes.Buffer
			if code := runRestore(t.Context(), &out, &errBuf, deps, "lab", src, false); code != exitcode.ExitSuccess {
				t.Fatalf("code = %d, stderr = %q", code, errBuf.String())
			}
			if string(fake.Restored) != layoutDump || given() != nil {
				t.Errorf("loaded %q with config %+v", fake.Restored, given())
			}
		})
	}
}
