package snapshotfile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const labYAML = "version: 1\nname: lab\n"

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
}

func labState(t *testing.T) *registry.State {
	t.Helper()
	isolate(t)
	plan := &types.LocalNetConfigPlan{Instance: "lab", Digest: "sha256:lab", Packages: []types.LocalNetConfigPackagePlan{{Name: "token"}, {Name: "assets"}, {Name: "later"}}}
	data, err := localnetconfig.EncodeSavedPlan(plan, []string{"assets", "token"}, map[string][]localnetconfig.ProvisionedDAR{
		"assets": {{Name: "assets-1.0.0", MainPackageID: "aaa", PackageIDs: []string{"aaa"}}, {Name: "model-1.0.0", MainPackageID: "bbb"}},
		"token":  {{Name: "token-2.0.0", MainPackageID: "ccc"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	state := registry.NewState("lab", "0.10.6")
	state.DataDir = t.TempDir()
	state.Topology = &registry.Topology{Source: "/lab/localnet.yaml", Digest: "sha256:lab", Applied: "sha256:lab"}
	for name, body := range map[string]string{configName: labYAML, planName: string(data), "localnetconfig/verify.json": "{}"} {
		path := filepath.Join(state.DataDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return state
}

func labFile(t *testing.T, state *registry.State, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(state.DataDir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestReader_ReadsTheConfigOfAnInstanceMadeFromAFile(t *testing.T) {
	state := labState(t)
	header := testHeader(0)
	if err := RecordConfig(state, &header); err != nil {
		t.Fatal(err)
	}
	if want := []types.SnapshotPackage{
		{Package: "token", DAR: "token-2.0.0", MainPackageID: "ccc"},
		{Package: "assets", DAR: "assets-1.0.0", MainPackageID: "aaa"},
		{Package: "assets", DAR: "model-1.0.0", MainPackageID: "bbb"},
	}; header.SchemaVersion != 5 || !slices.Equal(header.Packages, want) {
		t.Errorf("schema %d, packages %v, want %v", header.SchemaVersion, header.Packages, want)
	}
	r, err := Open(Source{Path: writeArchive(t, header, state)})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.State(); err != nil {
		t.Fatal(err)
	}
	if r.Config == nil || string(r.Config.YAML) != labYAML || string(r.Config.Plan) != labFile(t, state, planName) {
		t.Errorf("config = %+v", r.Config)
	}
	dump, err := r.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(dump); err != nil || string(body) != testDump {
		t.Errorf("dump = %q, %v", body, err)
	}
	if hdr, err := r.tar.Next(); err != io.EOF {
		t.Errorf("only the file and the plan travel with a snapshot, but %+v follows: %v", hdr, err)
	}
}

func TestRecordConfig_LeavesAPlainInstanceAtTheOldSchema(t *testing.T) {
	isolate(t)
	state := registry.NewState("demo", "0.10.6")
	state.Topology = registry.BuiltinTopology("0.10.6", nil, nil, nil)
	header := testHeader(0)
	if err := RecordConfig(state, &header); err != nil || header.SchemaVersion != 4 || header.Packages != nil {
		t.Fatalf("schema %d, packages %v, %v", header.SchemaVersion, header.Packages, err)
	}
	r, err := Open(Source{Path: writeArchive(t, header, state)})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.State(); err != nil || r.Config != nil {
		t.Errorf("config = %+v, %v", r.Config, err)
	}
	if _, err := r.Dump(); err != nil {
		t.Error(err)
	}
}

func planWithDigest(t *testing.T, digest string) string {
	t.Helper()
	data, err := localnetconfig.EncodeSavedPlan(&types.LocalNetConfigPlan{Instance: "lab", Digest: digest}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRecordConfig_NeedsTheFileAndThePlanThatWereApplied(t *testing.T) {
	const writeAgain = "write it again with `localnet config apply lab --file <file>`"
	for name, tc := range map[string]struct {
		file, body string
		want       []string
	}{
		"no file":        {configName, "", []string{"its copy cannot be used (open ", writeAgain}},
		"a broken file":  {configName, "not: [a, config", []string{"its copy cannot be used (localnetconfig/localnet.yaml:", writeAgain}},
		"a large file":   {configName, labYAML + "#" + strings.Repeat("a", maxConfigEntry), []string{"localnetconfig/localnet.yaml oversized: 4194326 bytes", writeAgain}},
		"no plan":        {planName, "", []string{"DevKit cannot take a snapshot of the instance without its saved plan: open "}},
		"a later plan":   {planName, `{"schema_version": 2}`, []string{"without its saved plan: plan.json has schema version 2; this DevKit reads version 1"}},
		"a large plan":   {planName, strings.Repeat(" ", maxConfigEntry+1), []string{"without its saved plan: localnetconfig/plan.json oversized"}},
		"an unsaved one": {planName, planWithDigest(t, "sha256:before"), []string{"the saved plan is not the one in the record of the instance; save it again with `localnet config apply lab`"}},
	} {
		t.Run(name, func(t *testing.T) {
			state := labState(t)
			path := filepath.Join(state.DataDir, filepath.FromSlash(tc.file))
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.body == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := Write(io.Discard, testHeader(ConfigSchemaVersion), state, os.DevNull, 0); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("an archive was written: %v", err)
				}
			}
			header := testHeader(0)
			err := RecordConfig(state, &header)
			for _, want := range tc.want {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q", err, want)
				}
			}
			if err != nil && strings.Contains(err.Error(), "--recreate") {
				t.Errorf("a remedy for a backup deletes the ledger: %v", err)
			}
		})
	}
}

func TestReader_RefusesAConfigThatIsNotTheOneOfTheRecord(t *testing.T) {
	for name, tc := range map[string]struct{ file, body, want string }{
		"a broken file": {configName, "not: [a, config", "the LocalNet config in the snapshot cannot be used: localnetconfig/localnet.yaml:"},
		"another plan":  {planName, planWithDigest(t, "sha256:other"), "corrupt archive: the saved plan is not the one in the record of the instance"},
		"no plan":       {planName, "{}", "the plan in the snapshot cannot be used: plan.json has schema version 0"},
	} {
		t.Run(name, func(t *testing.T) {
			state := labState(t)
			if err := os.WriteFile(filepath.Join(state.DataDir, filepath.FromSlash(tc.file)), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			r, err := Open(Source{Path: writeArchive(t, testHeader(ConfigSchemaVersion), state)})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, err := r.State(); err == nil || !strings.Contains(err.Error(), tc.want) || r.Config != nil {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
