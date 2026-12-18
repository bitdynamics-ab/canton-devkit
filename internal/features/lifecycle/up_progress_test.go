package lifecycle

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func TestRunUp_JSONProgressWritesOnlyProgressEvents(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	var out bytes.Buffer
	prog := progress.NewJSONProgress(types.OperationUp, "ndjson", &out)
	if code := runUpWithProgress(t, "ndjson", splice.LatestAlias, prog, &composeRunnerStub{}); code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d\n%s", code, out.String())
	}

	var events []types.ProgressEvent
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		var ev types.ProgressEvent
		if err := dec.Decode(&ev); err != nil {
			t.Fatalf("stdout line is not a ProgressEvent: %v\n%s", err, sc.Text())
		}
		events = append(events, ev)
	}
	if len(events) == 0 {
		t.Fatal("no events")
	}

	started := map[string]bool{}
	finished := map[string]bool{}
	var result *types.Instance
	for i, ev := range events {
		if ev.Seq != uint64(i+1) || ev.Operation != types.OperationUp || ev.Instance != "ndjson" || ev.SchemaVersion != types.SchemaVersion {
			t.Errorf("event %d envelope = %+v", i, ev)
		}
		switch ev.Kind {
		case types.ProgressStepStarted:
			started[ev.Step] = true
		case types.ProgressStepFinished:
			finished[ev.Step] = true
		case types.ProgressStepFailed:
			t.Errorf("unexpected step.failed: %+v", ev)
		case types.ProgressResult:
			raw, _ := json.Marshal(ev.Result)
			result = &types.Instance{}
			if err := json.Unmarshal(raw, result); err != nil {
				t.Fatalf("result is not an Instance: %v", err)
			}
		}
	}
	for _, step := range []progress.Step{progress.StepResolveVersion, progress.StepAcquireLock, progress.StepFetchSplice, progress.StepPersistState, progress.StepStartServices, progress.StepWaitHealthy} {
		if !started[string(step)] || !finished[string(step)] {
			t.Errorf("step %s started=%v finished=%v", step, started[string(step)], finished[string(step)])
		}
	}
	if result == nil || result.Name != "ndjson" {
		t.Errorf("result = %+v", result)
	}
	if last := events[len(events)-1]; last.Kind != types.ProgressDone {
		t.Errorf("last event = %+v, want done", last)
	}
}
