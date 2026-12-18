package lifecycle

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
)

func TestDownInstance_PublishesOperationStepsToTheInstanceTopic(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, hub := resumeMux(t)
	ch, cancel := hub.Subscribe(progress.TopicFor("ghost"))
	defer cancel()

	resp, err := http.Post(srv.URL+"/api/instances/ghost/down", "application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", resp.StatusCode)
	}

	var parts []string
	timeout := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-ch:
			var pe types.ProgressEvent
			if err := json.Unmarshal(ev.Data, &pe); err != nil {
				t.Fatalf("bad event payload: %v", err)
			}
			if pe.Kind == types.ProgressOutput {
				continue
			}
			parts = append(parts, string(pe.Operation)+"/"+string(pe.Kind)+":"+pe.Step)
			done = pe.Kind == types.ProgressDone
		case <-timeout:
			t.Fatalf("timed out; got %v", parts)
		}
	}
	want := "down/step.started:preflight down/step.finished:preflight down/done:"
	if got := strings.Join(parts, " "); got != want {
		t.Errorf("events\n got: %s\nwant: %s", got, want)
	}
}
