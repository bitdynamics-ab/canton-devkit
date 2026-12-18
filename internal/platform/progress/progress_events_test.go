package progress

import (
	"errors"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func recordEvents(op types.Operation, instance string) (*EventProgress, *[]types.ProgressEvent, *time.Time) {
	var got []types.ProgressEvent
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	p := NewEventProgress(op, instance, func(ev types.ProgressEvent) { got = append(got, ev) })
	p.now = func() time.Time { return clock }
	return p, &got, &clock
}

func TestEventProgress_StampsEnvelopeAndSequence(t *testing.T) {
	p, got, _ := recordEvents(types.OperationUp, "demo")
	p.StartStep(StepPreflight, "")
	p.Warn("dev secret")
	p.Done("ready")

	if len(*got) != 3 {
		t.Fatalf("got %d events, want 3", len(*got))
	}
	for i, ev := range *got {
		if ev.Seq != uint64(i+1) {
			t.Errorf("event %d seq = %d, want %d", i, ev.Seq, i+1)
		}
		if ev.SchemaVersion != types.SchemaVersion || ev.Operation != types.OperationUp || ev.Instance != "demo" {
			t.Errorf("event %d envelope = %+v", i, ev)
		}
		if ev.Time != "2026-12-04T10:00:00Z" {
			t.Errorf("event %d time = %q", i, ev.Time)
		}
	}
	kinds := []types.ProgressKind{types.ProgressStepStarted, types.ProgressWarn, types.ProgressDone}
	for i, k := range kinds {
		if (*got)[i].Kind != k {
			t.Errorf("event %d kind = %q, want %q", i, (*got)[i].Kind, k)
		}
	}
}

func TestEventProgress_TimesStepsFromStartToFinish(t *testing.T) {
	p, got, clock := recordEvents(types.OperationUp, "demo")
	p.StartStep(StepStartServices, "")
	*clock = clock.Add(1500 * time.Millisecond)
	p.FinishStep(StepStartServices, "")
	p.StartStep(StepWaitHealthy, "")
	*clock = clock.Add(250 * time.Millisecond)
	p.FailStep(StepWaitHealthy, "timed out", WithCode(errors.New("canton unhealthy"), ErrCodeContainerUnhealthy))

	finished, failed := (*got)[1], (*got)[3]
	if finished.ElapsedMs != 1500 {
		t.Errorf("finished elapsed_ms = %d, want 1500", finished.ElapsedMs)
	}
	if failed.ElapsedMs != 250 {
		t.Errorf("failed elapsed_ms = %d, want 250", failed.ElapsedMs)
	}
	if failed.Summary != "timed out" || failed.Cause != "canton unhealthy" || failed.ErrorCode != ErrCodeContainerUnhealthy {
		t.Errorf("failed event = %+v", failed)
	}
}

func TestEventProgress_FinishWithoutStartHasNoElapsed(t *testing.T) {
	p, got, _ := recordEvents(types.OperationDown, "demo")
	p.FinishStep(Step("stop_services"), "")
	if (*got)[0].ElapsedMs != 0 {
		t.Errorf("elapsed_ms = %d, want 0", (*got)[0].ElapsedMs)
	}
}

func TestEventProgress_OutputWritersEmitTrimmedLines(t *testing.T) {
	p, got, _ := recordEvents(types.OperationUp, "demo")
	_, _ = p.Out().Write([]byte("ledger ready\n"))
	_, _ = p.Err().Write([]byte("\n\n"))
	_, _ = p.Err().Write([]byte("warning: slow disk\n"))

	if len(*got) != 2 {
		t.Fatalf("got %d events, want 2", len(*got))
	}
	if (*got)[0].Stream != "stdout" || (*got)[0].Text != "ledger ready" {
		t.Errorf("stdout event = %+v", (*got)[0])
	}
	if (*got)[1].Stream != "stderr" || (*got)[1].Text != "warning: slow disk" {
		t.Errorf("stderr event = %+v", (*got)[1])
	}
}

func TestEventProgress_ResultCarriesPayload(t *testing.T) {
	p, got, _ := recordEvents(types.OperationSnapshot, "demo")
	p.Result(types.Snapshot{Instance: "demo"})
	if (*got)[0].Kind != types.ProgressResult {
		t.Fatalf("kind = %q", (*got)[0].Kind)
	}
	snap, ok := (*got)[0].Result.(types.Snapshot)
	if !ok || snap.Instance != "demo" {
		t.Errorf("result = %#v", (*got)[0].Result)
	}
}
func TestEventProgress_OutputStripsANSI(t *testing.T) {
	p, got, _ := recordEvents(types.OperationUp, "demo")
	_, _ = p.Out().Write([]byte("\x1b[1;32m✓\x1b[0m Stopping services\n"))
	if (*got)[0].Text != "✓ Stopping services" {
		t.Errorf("text = %q", (*got)[0].Text)
	}
}
