package localnet

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestSpliceMemoryFloors_NeverBelowDockerGate(t *testing.T) {
	if len(splice.SupportedVersions) == 0 {
		t.Fatal("splice.SupportedVersions is empty — catalogue failed to load")
	}
	for tag, v := range splice.SupportedVersions {
		min := splice.MinMemoryFor(v)
		if min < docker.DefaultMinMemoryBytes {
			t.Errorf("splice.MinMemoryFor(%q) = %d is BELOW docker.DefaultMinMemoryBytes = %d — "+
				"the preflight surfaces would admit a host the doctor gate rejects",
				tag, min, docker.DefaultMinMemoryBytes)
		}
		// The recommended floor must also dominate the hard minimum, or
		// the "recommended" hint would advise less than the gate requires.
		if rec := splice.RecommendedMemoryFor(v); rec < min {
			t.Errorf("splice.RecommendedMemoryFor(%q) = %d < MinMemoryFor = %d", tag, rec, min)
		}
	}
}
