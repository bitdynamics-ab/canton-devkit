package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TestCancelUp_NotInFlightReturns404(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	hub := stream.New()
	defer hub.Close()

	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)

	req := httptest.NewRequest(http.MethodDelete,
		"/api/instances/notrunning/up", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
	var body httpjson.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "NOT_FOUND" {
		t.Errorf("code = %q, want NOT_FOUND", body.Code)
	}
}

func TestCancelUp_InvalidNameReturns400(t *testing.T) {
	jobsReset()
	hub := stream.New()
	defer hub.Close()
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)

	req := httptest.NewRequest(http.MethodDelete,
		"/api/instances/Invalid_Name/up", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestCancelUp_NoHubReturns503(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, nil, Feature().Profiles)

	req := httptest.NewRequest(http.MethodDelete,
		"/api/instances/demo/up", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

func TestCancelUp_HappyPath_204AndCancelledEventEmitted(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	hub := stream.New()
	defer hub.Close()

	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)

	origUp := runUp
	t.Cleanup(func() { runUp = origUp })
	runUp = func(ctx context.Context, _ progress.Progress, _ *UpOptions) int {
		<-ctx.Done()
		return exitcode.ExitUserError
	}

	hub.EnableBuffering(progress.TopicFor("cancelme"), 32)
	ch, cancelSub := hub.SubscribeWithReplay(progress.TopicFor("cancelme"))
	defer cancelSub()

	postReq := httptest.NewRequest(http.MethodPost,
		"/api/instances",
		strings.NewReader(`{"name":"cancelme"}`))
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusAccepted {
		t.Fatalf("POST status = %d, want 202; body=%s", postRec.Code, postRec.Body.String())
	}

	time.Sleep(20 * time.Millisecond)

	delReq := httptest.NewRequest(http.MethodDelete,
		"/api/instances/cancelme/up", nil)
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Errorf("DELETE status = %d, want 204; body=%s", delRec.Code, delRec.Body.String())
	}

	deadline := time.After(2 * time.Second)
	sawCancelled := false
	for !sawCancelled {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("channel closed before cancelled event arrived")
			}
			if bytes.Contains(ev.Data, []byte(`"kind":"cancelled"`)) {
				sawCancelled = true
				if !bytes.Contains(ev.Data, []byte("user requested")) {
					t.Errorf("cancelled event missing reason; data=%s", ev.Data)
				}
			}
		case <-deadline:
			t.Fatal("timeout waiting for cancelled event on SSE topic")
		}
	}

	waitJobsDrain(t, time.Second)
}
