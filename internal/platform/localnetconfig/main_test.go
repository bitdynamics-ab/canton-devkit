package localnetconfig

import (
	"os"
	"path/filepath"
	"testing"
)

var shippedQualifiedVersions = qualifiedVersions

func TestMain(m *testing.M) {
	qualifiedVersions = []string{"0.10.2"}
	os.Exit(m.Run())
}

func withQualified(t *testing.T, versions ...string) {
	t.Helper()
	prev := qualifiedVersions
	qualifiedVersions = versions
	t.Cleanup(func() { qualifiedVersions = prev })
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}
