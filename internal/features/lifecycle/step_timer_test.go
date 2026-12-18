package lifecycle

import (
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
)

func TestStepTimer_RecordsFinishedStepsOnly(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	timer := newStepTimer(progress.NopProgress{})
	timer.now = func() time.Time { return clock }
	timer.StartStep(progress.StepPreflight, "")
	clock = clock.Add(300 * time.Millisecond)
	timer.FinishStep(progress.StepPreflight, "")
	timer.StartStep(progress.StepStartServices, "")
	timer.FailStep(progress.StepStartServices, "boom", nil)
	got := timer.Timings()
	if len(got) != 1 || got[0].Step != string(progress.StepPreflight) || got[0].Ms != 300 {
		t.Errorf("timings = %+v", got)
	}
}
