package localnet

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
)

func TestRunUp_JSONProgressWritesOnlyProgressEvents(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	var out bytes.Buffer
	prog := NewJSONProgress(types.OperationUp, "ndjson", &out)
	if code := runUpWithProgress(t, "ndjson", splice.LatestAlias, prog, &composeRunnerStub{}); code != ExitSuccess {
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
	for _, step := range []Step{StepResolveVersion, StepAcquireLock, StepFetchSplice, StepPersistState, StepStartServices, StepWaitHealthy} {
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

func TestValidateProgressMode(t *testing.T) {
	for _, mode := range []string{"text", "json", "github"} {
		if err := ValidateProgressMode(mode); err != nil {
			t.Errorf("%s: %v", mode, err)
		}
	}
	err := ValidateProgressMode("ndjson")
	if err == nil || !strings.Contains(err.Error(), `--progress must be one of text,json,github (got "ndjson")`) {
		t.Errorf("err = %v", err)
	}
}

func TestNewProgress_SelectsRendererByModeAndOperation(t *testing.T) {
	var out, errw bytes.Buffer
	if _, ok := NewProgress(ProgressModeText, types.OperationUp, "x", &out, &errw).(*TextProgress); !ok {
		t.Error("text up must keep TextProgress")
	}
	if _, ok := NewProgress(ProgressModeText, types.OperationApply, "x", &out, &errw).(*TextProgress); !ok {
		t.Error("text topology apply runs the steps of up, so it must use TextProgress")
	}
	if _, ok := NewProgress(ProgressModeText, types.OperationDown, "x", &out, &errw).(OperationTextProgress); !ok {
		t.Error("text down must use OperationTextProgress")
	}
	if _, ok := NewProgress(ProgressModeJSON, types.OperationSnapshot, "x", &out, &errw).(*EventProgress); !ok {
		t.Error("json must use EventProgress")
	}
	if _, ok := NewProgress(ProgressModeGitHub, types.OperationRestore, "x", &out, &errw).(*GitHubProgress); !ok {
		t.Error("github must use GitHubProgress")
	}
}

func TestGitHubProgress_GroupsStepsAndAnnotates(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.Mask("eyJ.secret.sig")
	g.StartStep(StepStopServices, "canton-demo")
	_, _ = g.Out().Write([]byte("Container demo-canton Stopped\n"))
	g.FinishStep(StepStopServices, "")
	g.Warn("100% disk: slow\nretrying")
	g.StartStep(StepDumpDatabase, "postgres")
	g.FailStep(StepDumpDatabase, "Dumping Postgres failed", errors.New("exit 1, see log: pg_dumpall"))
	g.Done("")

	want := "::add-mask::eyJ.secret.sig\n" +
		"::group::Stopping services (canton-demo)\n" +
		"Container demo-canton Stopped\n" +
		"::endgroup::\n" +
		"::warning::100%25 disk: slow%0Aretrying\n" +
		"::group::Dumping Postgres (postgres)\n" +
		"::endgroup::\n" +
		"::error title=Dumping Postgres::Dumping Postgres failed: exit 1, see log: pg_dumpall\n"
	if out.String() != want {
		t.Errorf("output mismatch\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
}

func TestGitHubProgress_EscapesAnnotationProperties(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.FailStep(Step("a:b,c"), "boom", nil)
	if got := out.String(); got != "::error title=a%3Ab%2Cc::boom\n" {
		t.Errorf("got %q", got)
	}
}

func TestGitHubProgress_StartClosesAnOpenGroup(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.StartStep(StepAcquireLock, "")
	g.StartStep(StepQuiesce, "")
	g.Done("Snapshot saved")
	want := "::group::Acquiring instance lock\n::endgroup::\n::group::Pausing writers\n::endgroup::\nSnapshot saved\n"
	if out.String() != want {
		t.Errorf("got\n%s", out.String())
	}
}
