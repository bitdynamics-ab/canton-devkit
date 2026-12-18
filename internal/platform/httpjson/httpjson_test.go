package httpjson

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"strings"
	"testing"
)

func TestWriteError_5xxDoesNotLeakCausePath(t *testing.T) {
	cause := errors.New("read /home/user/.canton-devkit/secret/state.json: permission denied")
	rec := newTestRecorder()
	WriteError(rec, http.StatusInternalServerError, "internal error", cause)

	body := rec.body.String()
	for _, leak := range []string{
		"/home/user",
		".canton-devkit/secret",
		"permission denied",
	} {
		if strings.Contains(body, leak) {
			t.Errorf("5xx body leaked %q:\n%s", leak, body)
		}
	}
}

func TestWriteError_5xxLogsCauseServerSide(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Default().Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	cause := errors.New("read /tmp/state.json: missing")
	rec := newTestRecorder()
	WriteError(rec, http.StatusInternalServerError, "internal error", cause)

	if !strings.Contains(buf.String(), "missing") ||
		!strings.Contains(buf.String(), "/tmp/state.json") {
		t.Errorf("5xx cause not logged server-side:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "handler error:") {
		t.Errorf("log line missing 'handler error:' prefix:\n%s", buf.String())
	}
}

func TestWriteError_4xxDoesNotLog(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Default().Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	WriteError(newTestRecorder(), http.StatusBadRequest, "bad request",
		errors.New("client typed garbage"))

	if strings.Contains(buf.String(), "handler error:") {
		t.Errorf("4xx logged via handler-error stream (would flood logs with client input):\n%s", buf.String())
	}
}

type testRecorder struct {
	hdr  http.Header
	code int
	body bytes.Buffer
}

func newTestRecorder() *testRecorder {
	return &testRecorder{hdr: http.Header{}}
}
func (r *testRecorder) Header() http.Header         { return r.hdr }
func (r *testRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }
func (r *testRecorder) WriteHeader(code int)        { r.code = code }
