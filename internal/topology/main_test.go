package topology

import (
	"os"
	"testing"
)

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
