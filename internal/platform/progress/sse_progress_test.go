package progress

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TestSSEProgress_PublishesTypedStepEvents(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(TopicFor("demo"), 32)

	p := NewSSEProgress(hub, "demo", types.OperationUp)
	p.StartStep(StepPreflight, "")
	p.UpdateStep(StepStartServices, "11/15 containers up", 71)
	p.FinishStep(StepStartServices, "")
	p.FailStep(StepWaitHealthy, "Timed out", errors.New("ctx done"))
	p.Warn("dev secret in use")
	p.Done("LocalNet ready")

	ch, cancel := hub.SubscribeWithReplay(TopicFor("demo"))
	defer cancel()
	events := drain(t, ch, 6, time.Second)

	type got struct {
		kind, step, detail, summary, cause, message string
		percent                                     int
	}
	parsed := make([]got, len(events))
	for i, ev := range events {
		var raw map[string]any
		if err := json.Unmarshal(ev.Data, &raw); err != nil {
			t.Fatalf("event %d JSON decode: %v", i, err)
		}
		parsed[i] = got{
			kind:    str(raw["kind"]),
			step:    str(raw["step"]),
			detail:  str(raw["detail"]),
			summary: str(raw["summary"]),
			cause:   str(raw["cause"]),
			message: str(raw["message"]),
			percent: intOf(raw["percent"]),
		}
	}

	want := []got{
		{kind: "step.started", step: "preflight"},
		{kind: "step.progress", step: "start_services", detail: "11/15 containers up", percent: 71},
		{kind: "step.finished", step: "start_services"},
		{kind: "step.failed", step: "wait_healthy", summary: "Timed out", cause: "ctx done"},
		{kind: "warn", message: "dev secret in use"},
		{kind: "done", detail: "LocalNet ready"},
	}
	for i, w := range want {
		if parsed[i] != w {
			t.Errorf("event %d:\n  got  %+v\n  want %+v", i, parsed[i], w)
		}
	}
}

func TestSSEProgress_IDsMonotonic(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(TopicFor("demo"), 64)

	p := NewSSEProgress(hub, "demo", types.OperationUp)
	for i := 0; i < 20; i++ {
		p.Warn(fmt.Sprintf("msg%d", i))
	}

	ch, cancel := hub.SubscribeWithReplay(TopicFor("demo"))
	defer cancel()
	events := drain(t, ch, 20, time.Second)

	for i := 0; i < len(events)-1; i++ {
		gotN, _ := strconv.ParseUint(events[i].ID, 10, 64)
		nextN, _ := strconv.ParseUint(events[i+1].ID, 10, 64)
		if gotN >= nextN {
			t.Errorf("event %d ID=%q not before %d ID=%q",
				i, events[i].ID, i+1, events[i+1].ID)
		}
	}
	if events[0].ID != "1" {
		t.Errorf("first event ID = %q, want %q (monotonic from 1)", events[0].ID, "1")
	}
}

func TestSSEProgress_OutErrEmitOutputEvents(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(TopicFor("demo"), 32)

	p := NewSSEProgress(hub, "demo", types.OperationUp)
	if _, err := p.Out().Write([]byte("ledger ready\n")); err != nil {
		t.Fatalf("Out write: %v", err)
	}
	if _, err := p.Err().Write([]byte("warning: dev secret\n")); err != nil {
		t.Fatalf("Err write: %v", err)
	}

	ch, cancel := hub.SubscribeWithReplay(TopicFor("demo"))
	defer cancel()
	events := drain(t, ch, 2, time.Second)

	var stdout, stderr types.ProgressEvent
	for _, ev := range events {
		var pl types.ProgressEvent
		if err := json.Unmarshal(ev.Data, &pl); err != nil {
			t.Fatalf("decode: %v", err)
		}
		switch pl.Stream {
		case "stdout":
			stdout = pl
		case "stderr":
			stderr = pl
		}
	}
	if stdout.Kind != types.ProgressOutput || stdout.Text != "ledger ready" {
		t.Errorf("stdout event = %+v, want kind=output text=\"ledger ready\"", stdout)
	}
	if stderr.Kind != types.ProgressOutput || stderr.Text != "warning: dev secret" {
		t.Errorf("stderr event = %+v, want kind=output text=\"warning: dev secret\"", stderr)
	}
}

func TestSSEProgress_OutWriter_EmptyAndWhitespaceWritesSkipped(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(TopicFor("demo"), 8)

	p := NewSSEProgress(hub, "demo", types.OperationUp)
	_, _ = p.Out().Write([]byte(""))
	_, _ = p.Out().Write([]byte("\n"))
	_, _ = p.Out().Write([]byte("\n\n"))
	_, _ = p.Out().Write([]byte("real content\n"))

	ch, cancel := hub.SubscribeWithReplay(TopicFor("demo"))
	defer cancel()
	events := drain(t, ch, 1, time.Second)
	if len(events) != 1 {
		t.Fatalf("want 1 event, got %d", len(events))
	}
	var pl types.ProgressEvent
	if err := json.Unmarshal(events[0].Data, &pl); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if pl.Text != "real content" {
		t.Errorf("text=%q, want %q", pl.Text, "real content")
	}
}

func TestSSEProgress_TopicNamespaced(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(TopicFor("alpha"), 8)
	hub.EnableBuffering(TopicFor("beta"), 8)

	pa := NewSSEProgress(hub, "alpha", types.OperationUp)
	pb := NewSSEProgress(hub, "beta", types.OperationUp)
	pa.Warn("alpha-msg")
	pb.Warn("beta-msg")

	chA, cancelA := hub.SubscribeWithReplay(TopicFor("alpha"))
	defer cancelA()
	chB, cancelB := hub.SubscribeWithReplay(TopicFor("beta"))
	defer cancelB()

	evA := drain(t, chA, 1, time.Second)
	evB := drain(t, chB, 1, time.Second)

	if !strings.Contains(string(evA[0].Data), "alpha-msg") {
		t.Errorf("alpha subscriber got non-alpha event: %s", evA[0].Data)
	}
	if !strings.Contains(string(evB[0].Data), "beta-msg") {
		t.Errorf("beta subscriber got non-beta event: %s", evB[0].Data)
	}
}

func TestSSEProgress_EventsCarryTheSharedEnvelope(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(TopicFor("demo"), 8)

	p := NewSSEProgress(hub, "demo", types.OperationSnapshot)
	p.StartStep(Step("dump_database"), "")

	ch, cancel := hub.SubscribeWithReplay(TopicFor("demo"))
	defer cancel()
	events := drain(t, ch, 1, time.Second)
	var ev types.ProgressEvent
	if err := json.Unmarshal(events[0].Data, &ev); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ev.SchemaVersion != types.SchemaVersion || ev.Operation != types.OperationSnapshot ||
		ev.Instance != "demo" || ev.Seq != 1 || ev.Time == "" {
		t.Errorf("envelope = %+v", ev)
	}
	if events[0].ID != "1" {
		t.Errorf("SSE id = %q, want the event seq 1", events[0].ID)
	}
}

func TestPublishCancelled_UsesTheSharedEvent(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(TopicFor("demo"), 8)

	PublishCancelled(hub, "demo", "user cancelled")

	ch, cancel := hub.SubscribeWithReplay(TopicFor("demo"))
	defer cancel()
	events := drain(t, ch, 1, time.Second)
	var ev types.ProgressEvent
	if err := json.Unmarshal(events[0].Data, &ev); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ev.Kind != types.ProgressCancelled || ev.Reason != "user cancelled" || ev.Instance != "demo" {
		t.Errorf("cancelled event = %+v", ev)
	}
	if events[0].ID != "" {
		t.Errorf("SSE id = %q, want none for the synthetic cancel marker", events[0].ID)
	}
}

func TestSSEProgress_SatisfiesProgressInterface(t *testing.T) {
	var _ Progress = (*SSEProgress)(nil)
}

func drain(t *testing.T, ch <-chan stream.Event, n int, timeout time.Duration) []stream.Event {
	t.Helper()
	out := make([]stream.Event, 0, n)
	deadline := time.After(timeout)
	for len(out) < n {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed at %d/%d events", len(out), n)
			}
			out = append(out, ev)
		case <-deadline:
			t.Fatalf("timeout at %d/%d events", len(out), n)
		}
	}
	return out
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func intOf(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}
