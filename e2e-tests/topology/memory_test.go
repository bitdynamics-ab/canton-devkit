package topology

import (
	"os"
	"testing"
	"time"
)

func memTag() string {
	if tag := os.Getenv("DEVKIT_E2E_TOPOLOGY_MEM_TAG"); tag != "" {
		return tag
	}
	tags := spliceTags()
	return tags[len(tags)-1]
}

func TestMemoryCalibration(t *testing.T) {
	requireTopologyE2E(t)
	if resultsDir() == "" {
		t.Skipf("set %s to a directory to record memory samples", resultsEnv)
	}
	tag := memTag()
	t.Run("sv-only", func(t *testing.T) {
		bootGeneratedValidators(t, "gmem0", tag, nil, false)
	})
	t.Run("sv-plus-two-generated", func(t *testing.T) {
		bootGeneratedValidators(t, "gmem2", tag, genValidators("alice", "bob"), false)
	})
	t.Run("default-three-roles", func(t *testing.T) {
		s := newStack(t, stackSpec{Name: "gmemdef", Tag: tag, Profiles: []string{"sv", "app-provider", "app-user"}})
		s.mustDC(20*time.Minute, "up", "-d")
		s.waitHealthy(25*time.Minute, "canton", "splice")
		settle(t)
	})
}
