package progress

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
)

func TestOperationSteps_StartFinishesThePreviousStep(t *testing.T) {
	p, got, _ := recordEvents(opSave, "demo")
	steps := NewOperationSteps(p)
	steps.Start(stepQuiet, "")
	steps.Start(stepShown, "canton-demo")
	steps.Done("saved")

	want := []struct {
		kind types.ProgressKind
		step Step
	}{
		{types.ProgressStepStarted, stepQuiet},
		{types.ProgressStepFinished, stepQuiet},
		{types.ProgressStepStarted, stepShown},
		{types.ProgressStepFinished, stepShown},
		{types.ProgressDone, Step{}},
	}
	if len(*got) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(*got), len(want), *got)
	}
	for i, w := range want {
		if (*got)[i].Kind != w.kind || (*got)[i].Step != w.step.Name {
			t.Errorf("event %d = %s/%s, want %s/%s", i, (*got)[i].Kind, (*got)[i].Step, w.kind, w.step.Name)
		}
	}
}

func TestOperationSteps_ExitWritesTheErrorAndFailsTheActiveStep(t *testing.T) {
	var errw bytes.Buffer
	var failed []string
	prog := &recordingProgress{err: &errw, onFail: func(step Step, summary string, cause error) {
		failed = append(failed, step.Name+"|"+summary+"|"+cause.Error())
	}}
	steps := NewOperationSteps(prog)
	steps.Start(stepDump, "postgres")
	if code := steps.Exit(exitcode.ExitRuntimeFailure, errors.New("dump database: exit 1")); code != exitcode.ExitRuntimeFailure {
		t.Errorf("code = %d", code)
	}
	if errw.String() != "dump database: exit 1\n" {
		t.Errorf("stderr = %q", errw.String())
	}
	if len(failed) != 1 || failed[0] != "dump_step|Dumping data failed|dump database: exit 1" {
		t.Errorf("failed = %v", failed)
	}
	steps.Done("")
	if prog.finished != 0 {
		t.Errorf("a failed step must not be finished again (finished %d)", prog.finished)
	}
}

type recordingProgress struct {
	NopProgress
	err      *bytes.Buffer
	onFail   func(Step, string, error)
	finished int
}

func (r *recordingProgress) FinishStep(Step, string) { r.finished++ }

func (r *recordingProgress) FailStep(step Step, summary string, cause error) {
	r.onFail(step, summary, cause)
}

func (r *recordingProgress) Err() io.Writer { return r.err }
