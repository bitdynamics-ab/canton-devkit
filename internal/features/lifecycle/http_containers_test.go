package lifecycle

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestAnnotateOneShots(t *testing.T) {
	health := []ContainerHealth{
		{Service: "multi-sync-startup", State: "exited", ExitCode: 0},
		{Service: "splice-init", State: "exited", ExitCode: 3},
		{Service: "canton", State: "exited", ExitCode: 0},
		{Service: "splice", State: "running", Health: "healthy"},
		{Service: "splice", State: "running", Health: "starting"},
	}
	annotateOneShots(health, &registry.State{OneShotServices: []string{"splice-init"}})
	want := []struct {
		oneShot bool
		verdict docker.Verdict
	}{
		{true, docker.VerdictCompleted},
		{true, docker.VerdictFailed},
		{false, docker.VerdictFailed},
		{false, docker.VerdictReady},
		{false, docker.VerdictWaiting},
	}
	for i, w := range want {
		if health[i].OneShot != w.oneShot || health[i].Verdict != w.verdict {
			t.Errorf("%s (%s, exit %d): one_shot=%v verdict=%q, want one_shot=%v verdict=%q",
				health[i].Service, health[i].State, health[i].ExitCode,
				health[i].OneShot, health[i].Verdict, w.oneShot, w.verdict)
		}
	}
}
