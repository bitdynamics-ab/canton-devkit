package localnetconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var shippedVersions = qualifiedVersions

func builtDARs(t *testing.T, dir string, data []byte) string {
	t.Helper()
	built := t.TempDir()
	f, _ := Parse(data)
	if f == nil {
		return built
	}
	for _, p := range f.Packages.List {
		if p.DAR != "" && fileExists(filepath.Join(dir, strings.TrimSuffix(p.DAR, ".dar"), damlProjectFile)) {
			writeFile(t, filepath.Join(built, p.DAR), "")
		}
	}
	return built
}

func TestExamplesHaveNoErrorsOrWarnings(t *testing.T) {
	withQualified(t, shippedVersions...)
	var files []string
	for _, pattern := range []string{"*", filepath.Join("localnet", "*")} {
		found, err := filepath.Glob(filepath.Join(repoRoot(t), "examples", pattern, "localnet.yaml"))
		if err != nil || len(found) == 0 {
			t.Fatalf("no example LocalNet config files in examples/%s: %v", pattern, err)
		}
		files = append(files, found...)
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(path)
		r := Check(data, CheckOptions{Strict: true, Dirs: []string{dir, builtDARs(t, dir, data)}})
		if !r.Valid {
			t.Errorf("%s: %+v", path, r.Issues)
		}
	}
}

func TestProjectAndDARExampleDiffersFromTheHyphenatedFixtureOnlyInItsVersion(t *testing.T) {
	example, err := os.ReadFile(filepath.Join(repoRoot(t), "examples", "localnet", "project-and-dar", "localnet.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join("testdata", "hyphenated-keys-splice-0.8.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(string(fixture), "splice: 0.8.3\n", "splice: 0.11.0\n", 1)
	if want == string(fixture) || string(example) != want {
		t.Errorf("examples/localnet/project-and-dar/localnet.yaml is not testdata/hyphenated-keys-splice-0.8.yaml with splice: 0.11.0:\n%s", example)
	}
}
