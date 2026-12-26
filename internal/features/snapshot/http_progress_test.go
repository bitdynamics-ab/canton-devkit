package snapshot

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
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
	installFake(t, &fakeArchiver{Dump: []byte("-- pg_dumpall\n"), DBCount: 1})
	seedInstance(t, "sse", "0.6.4", registry.StatusRunning)

	srv, hub := snapshotMuxWithHub(t, registryDeps())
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
	installFake(t, &fakeArchiver{Dump: []byte("x")})
	seedInstance(t, "stopped", "0.6.4", registry.StatusStopped)

	srv, hub := snapshotMuxWithHub(t, registryDeps())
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
	installFake(t, &fakeArchiver{Dump: []byte("-- pg_dumpall\n"), DBCount: 1})
	seedInstance(t, "busy", "0.6.4", registry.StatusRunning)

	deps := registryDeps()
	deps.JobActive = func(name string) bool { return name == "busy" }
	srv, hub := snapshotMuxWithHub(t, deps)
	topic := progress.TopicFor("busy")
	hub.EnableBuffering(topic, progress.BufferCap)
	progress.NewSSEProgress(hub, "busy", types.Operation("up")).StartStep(progress.Step{Name: "start_services"}, "")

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
		if err := json.Unmarshal(ev.Data, &pe); err != nil || pe.Operation != types.Operation("up") || pe.Step != "start_services" {
			t.Errorf("first replayed event = %s (%v), want the up job's start_services", ev.Data, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the up job's replay buffer was cleared by the snapshot")
	}
}
