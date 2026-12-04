package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/snapshot"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/stream"
)

func collectStructured(t *testing.T, ch <-chan stream.Event) []types.ProgressEvent {
	t.Helper()
	var got []types.ProgressEvent
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			var pe types.ProgressEvent
			if err := json.Unmarshal(ev.Data, &pe); err != nil {
				t.Fatalf("bad event payload: %v", err)
			}
			if pe.Kind == types.ProgressOutput {
				continue
			}
			got = append(got, pe)
			if pe.Kind == types.ProgressDone || pe.Kind == types.ProgressStepFailed {
				return got
			}
		case <-timeout:
			t.Fatalf("timed out; got %v", got)
		}
	}
}

func TestSnapshot_PublishesOperationStepsToTheInstanceTopic(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	restore := snapshot.SetArchiverForTest(&snapshot.FakeArchiver{Dump: []byte("-- pg_dumpall\n"), DBCount: 1})
	defer restore()
	seedSnapshotState(t, "sse", registry.StatusRunning)

	srv, hub := snapshotMuxWithHub(t)
	ch, cancel := hub.Subscribe(progress.TopicFor("sse"))
	defer cancel()

	resp, err := http.Post(srv.URL+"/api/instances/sse/snapshot", "application/octet-stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	var parts []string
	for _, pe := range collectStructured(t, ch) {
		parts = append(parts, string(pe.Operation)+"/"+string(pe.Kind)+":"+pe.Step)
	}
	got := strings.Join(parts, " ")
	want := "snapshot/step.started:preflight snapshot/step.finished:preflight " +
		"snapshot/step.started:quiesce snapshot/step.finished:quiesce " +
		"snapshot/step.started:dump_database snapshot/step.finished:dump_database " +
		"snapshot/step.started:write_archive snapshot/step.finished:write_archive " +
		"snapshot/result: snapshot/done:"
	if got != want {
		t.Errorf("events\n got: %s\nwant: %s", got, want)
	}
}

func TestSnapshot_FailurePublishesTheCauseOnStepFailed(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	restore := snapshot.SetArchiverForTest(&snapshot.FakeArchiver{Dump: []byte("x")})
	defer restore()
	seedSnapshotState(t, "stopped", registry.StatusStopped)

	srv, hub := snapshotMuxWithHub(t)
	ch, cancel := hub.Subscribe(progress.TopicFor("stopped"))
	defer cancel()

	resp, err := http.Post(srv.URL+"/api/instances/stopped/snapshot", "application/octet-stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "snapshot failed") {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	got := collectStructured(t, ch)
	last := got[len(got)-1]
	if last.Kind != types.ProgressStepFailed || last.Step != "preflight" || !strings.Contains(last.Cause, "is not running") {
		t.Errorf("last event = %+v", last)
	}
}

func TestSnapshot_LeavesAnActiveJobsReplayBufferAlone(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	restore := snapshot.SetArchiverForTest(&snapshot.FakeArchiver{Dump: []byte("-- pg_dumpall\n"), DBCount: 1})
	defer restore()
	seedSnapshotState(t, "busy", registry.StatusRunning)

	srv, hub := snapshotMuxWithHub(t)
	if !jobs.Register("busy", func() {}) {
		t.Fatal("register job")
	}
	defer jobs.Unregister("busy")
	topic := progress.TopicFor("busy")
	hub.EnableBuffering(topic, progressBufferCap)
	progress.New(hub, "busy").StartStep("start_services", "")

	resp, err := http.Post(srv.URL+"/api/instances/busy/snapshot", "application/octet-stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	ch, cancel := hub.SubscribeWithReplay(topic)
	defer cancel()
	select {
	case ev := <-ch:
		var pe types.ProgressEvent
		if err := json.Unmarshal(ev.Data, &pe); err != nil || pe.Operation != types.OperationUp || pe.Step != "start_services" {
			t.Errorf("first replayed event = %s (%v), want the up job's start_services", ev.Data, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the up job's replay buffer was cleared by the snapshot")
	}
}
