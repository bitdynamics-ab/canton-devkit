package localnet

import (
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

type stepTimer struct {
	Progress
	now     func() time.Time
	started map[Step]time.Time
	timings []registry.StepTiming
}

func newStepTimer(p Progress) *stepTimer {
	return &stepTimer{Progress: p, now: time.Now, started: map[Step]time.Time{}}
}

func (t *stepTimer) StartStep(step Step, detail string) {
	t.started[step] = t.now()
	t.Progress.StartStep(step, detail)
}

func (t *stepTimer) FinishStep(step Step, detail string) {
	if at, ok := t.started[step]; ok {
		t.timings = append(t.timings, registry.StepTiming{Step: string(step), Ms: t.now().Sub(at).Milliseconds()})
		delete(t.started, step)
	}
	t.Progress.FinishStep(step, detail)
}

func (t *stepTimer) Timings() []registry.StepTiming {
	return append([]registry.StepTiming(nil), t.timings...)
}
