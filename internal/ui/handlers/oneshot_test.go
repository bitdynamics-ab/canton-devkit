package handlers

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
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

func TestEvalStatus_CompletedOneShotsDoNotDegradeStatus(t *testing.T) {
	healthy := ContainerHealth{Service: "canton", State: "running", Health: "healthy"}
	completed := ContainerHealth{Service: "multi-sync-startup", State: "exited", ExitCode: 0, OneShot: true}
	failedOneShot := ContainerHealth{Service: "multi-sync-startup", State: "exited", ExitCode: 1, OneShot: true}

	if got := evalStatus(registry.StatusPartial, []ContainerHealth{healthy, completed}, nil); got != registry.StatusRunning {
		t.Errorf("healthy + completed one-shot = %q, want %q", got, registry.StatusRunning)
	}
	if got := evalStatus(registry.StatusRunning, []ContainerHealth{healthy, failedOneShot}, nil); got == registry.StatusRunning {
		t.Errorf("healthy + failed one-shot = %q, want a degraded status", got)
	}
}
