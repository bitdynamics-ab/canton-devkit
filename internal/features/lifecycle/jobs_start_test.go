package lifecycle

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TestStartJob_RunsOneJobPerInstanceAndStreamsIt(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	jobsReset()
	hub := stream.New()
	t.Cleanup(hub.Close)
	events, unsubscribe := hub.Subscribe(progress.TopicFor("lab"))
	defer unsubscribe()

	var deadline time.Time
	first := httptest.NewRecorder()
	StartJob(first, hub, "lab", types.OperationApply, "config apply", time.Minute, func(ctx context.Context, prog progress.Progress) int {
		deadline, _ = ctx.Deadline()
		prog.StartStep(progress.StepProvision, "")
		<-ctx.Done()
		prog.FailStep(progress.StepProvision, "stopped", ctx.Err())
		return exitcode.ExitTimeout
	})
	var accepted types.CreateInstanceAccepted
	if err := json.Unmarshal(first.Body.Bytes(), &accepted); err != nil || first.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s (%v)", first.Code, first.Body, err)
	}
	if accepted.Instance != "lab" || accepted.EventsURL != "/api/instances/lab/events" {
		t.Errorf("accepted = %+v", accepted)
	}
	next := func() types.ProgressEvent {
		t.Helper()
		select {
		case ev := <-events:
			var pe types.ProgressEvent
			if err := json.Unmarshal(ev.Data, &pe); err != nil {
				t.Fatal(err)
			}
			return pe
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
		}
		return types.ProgressEvent{}
	}
	if ev := next(); ev.Kind != types.ProgressStepStarted || ev.Operation != types.OperationApply || ev.Instance != "lab" {
		t.Errorf("first event = %+v", ev)
	}
	if left := time.Until(deadline); left <= 0 || left > time.Minute {
		t.Errorf("the job may run for %s", left)
	}
	if !JobActive("lab") {
		t.Error("the job is not active")
	}

	second := httptest.NewRecorder()
	StartJob(second, hub, "lab", types.OperationApply, "config apply", time.Minute, func(context.Context, progress.Progress) int {
		t.Error("a second job ran")
		return exitcode.ExitSuccess
	})
	if second.Code != http.StatusConflict || !strings.Contains(second.Body.String(), "INSTANCE_CREATING") {
		t.Errorf("status %d: %s", second.Code, second.Body)
	}

	jobs.Cancel("lab")
	if ev := next(); ev.Kind != types.ProgressStepFailed || ev.Cause != context.Canceled.Error() {
		t.Errorf("last event = %+v", ev)
	}
	waitJobsDrain(t, time.Second)
	if JobActive("lab") {
		t.Error("the job is still active")
	}
}

func TestStartJob_KeepsTheEventsOfARunThatEndedAtOnce(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	jobsReset()
	hub := stream.New()
	t.Cleanup(hub.Close)
	StartJob(httptest.NewRecorder(), hub, "lab", types.OperationApply, "config apply", time.Minute, func(_ context.Context, prog progress.Progress) int {
		prog.FailStep(progress.StepProvision, "failed at once", nil)
		return exitcode.ExitUserError
	})
	waitJobsDrain(t, 5*time.Second)
	events, unsubscribe := hub.SubscribeWithReplay(progress.TopicFor("lab"))
	defer unsubscribe()
	select {
	case ev := <-events:
		if !strings.Contains(string(ev.Data), "failed at once") {
			t.Errorf("event %s", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Error("a page that listens after the run sees nothing")
	}
}

func TestARunningJobIsNotCalledABringUp(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv, hub := resumeMux(t)
	for name, status := range map[string]registry.Status{"lab": registry.StatusRunning, "new": registry.StatusCreating} {
		seedInstance(t, name, "0.10.4", nil, status)
		StartJob(httptest.NewRecorder(), hub, name, types.OperationApply, "config apply", time.Minute, func(ctx context.Context, _ progress.Progress) int {
			<-ctx.Done()
			return exitcode.ExitTimeout
		})
	}
	t.Cleanup(func() {
		jobs.Cancel("lab")
		jobs.Cancel("new")
		waitJobsDrain(t, time.Second)
	})
	ask := func(method, path string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}
	stops := [][2]string{{http.MethodPost, "/down"}, {http.MethodDelete, "?force=true"}}
	for _, call := range append(stops, [2]string{http.MethodPost, "/up"}, [2]string{http.MethodPost, "/recreate"}) {
		code, body := ask(call[0], "/api/instances/lab"+call[1])
		if code != http.StatusConflict || !strings.Contains(body, "instance lab has another operation running") || strings.Contains(body, "cancel") {
			t.Errorf("%s %s: status %d: %s", call[0], call[1], code, body)
		}
	}
	for _, call := range stops {
		code, body := ask(call[0], "/api/instances/new"+call[1])
		if code != http.StatusConflict || !strings.Contains(body, "instance new is being created") {
			t.Errorf("%s %s: status %d: %s", call[0], call[1], code, body)
		}
	}
}
