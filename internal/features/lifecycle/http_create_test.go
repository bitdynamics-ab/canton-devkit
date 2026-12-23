package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TestCreate_ValidationRejectsBadName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	hub := stream.New()
	defer hub.Close()
	handler := handleCreate(hub, Feature().Profiles)

	cases := []struct {
		name     string
		body     string
		wantCode int
		wantTag  string
	}{
		{
			name:     "malformed JSON",
			body:     `{"name": invalid`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "empty name",
			body:     `{"name":""}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "uppercase name (not DNS label)",
			body:     `{"name":"MyStack"}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "underscore (not DNS label)",
			body:     `{"name":"my_stack"}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "relative base dir of a config",
			body:     `{"name":"lab","config_yaml":"version: 1\n","config_base_dir":"lab"}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "a relative package path without a base dir",
			body:     `{"name":"lab","config_yaml":"version: 1\npackages: [{dar: deps/app.dar}]\n"}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "a config without a name",
			body:     `{"config_yaml":"version: 1\n"}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "a config with a port base",
			body:     `{"name":"lab","config_yaml":"version: 1\n","port_base":20000}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
		{
			name:     "a config with the multi-sync profile",
			body:     `{"name":"lab","config_yaml":"version: 1\n","profiles":["multi-sync"]}`,
			wantCode: http.StatusBadRequest,
			wantTag:  "INVALID_REQUEST",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/instances",
				strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			handler(rec, req)

			if rec.Code != tc.wantCode {
				t.Errorf("status = %d, want %d (body: %s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			var body httpjson.ErrorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error body: %v\nraw: %s", err, rec.Body.String())
			}
			if body.Code != tc.wantTag {
				t.Errorf("code = %q, want %q", body.Code, tc.wantTag)
			}
		})
	}
}

func TestCreate_OversizedBodyRejected(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	hub := stream.New()
	defer hub.Close()
	handler := handleCreate(hub, Feature().Profiles)

	body := createBody(t, types.CreateInstanceRequest{Name: "lab", ConfigYAML: "version: 1\n#" + strings.Repeat("a", createBodyMax)})
	req := httptest.NewRequest(http.MethodPost, "/api/instances",
		bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413; body: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "limited to 256 KiB") {
		t.Errorf("the refusal does not name the limit: %s", rec.Body.String())
	}
}

func createBody(t *testing.T, req types.CreateInstanceRequest) []byte {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func createWithUp(t *testing.T, body []byte) (*httptest.ResponseRecorder, chan *UpOptions) {
	t.Helper()
	isolateWithoutDocker(t)
	jobsReset()
	upOpts := stubStartPath(t, nil)
	hub := stream.New()
	t.Cleanup(func() { waitJobsDrain(t, 5*time.Second); hub.Close() })
	rec := httptest.NewRecorder()
	handleCreate(hub, Feature().Profiles)(rec, httptest.NewRequest(http.MethodPost, "/api/instances", bytes.NewReader(body)))
	return rec, upOpts
}

func nextUp(t *testing.T, upOpts <-chan *UpOptions) *UpOptions {
	t.Helper()
	select {
	case opts := <-upOpts:
		return opts
	case <-time.After(5 * time.Second):
		t.Fatal("up never ran")
		return nil
	}
}

func TestCreate_TakesTheNameFromTheConfig(t *testing.T) {
	rec, upOpts := createWithUp(t, []byte(`{"config_yaml":"version: 1\nname: from-file\n"}`))
	var accepted types.CreateInstanceAccepted
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &accepted) != nil || accepted.Instance != "from-file" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if opts := nextUp(t, upOpts); opts.Name != "from-file" || opts.Config == nil {
		t.Fatalf("up opts %+v", opts)
	}
}

func TestCreate_TakesAConfigOf100KB(t *testing.T) {
	yaml := labConfig + "#" + strings.Repeat("a", 100<<10) + "\n"
	base := t.TempDir()
	rec, upOpts := createWithUp(t, createBody(t, types.CreateInstanceRequest{Name: "lab", ConfigYAML: yaml, ConfigBaseDir: base, IgnoreRemote: true}))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if opts := nextUp(t, upOpts); string(opts.Config.YAML) != yaml || !slices.Equal(opts.Config.Dirs, []string{base}) || !opts.IgnoreRemote {
		t.Fatalf("up opts %+v with %d bytes of %d", opts, len(opts.Config.YAML), len(yaml))
	}
}

func TestCreate_PreflightUsesTheVersionAndMemoryOfTheConfig(t *testing.T) {
	var version string
	var memory types.LocalNetConfigMemory
	prev := runPreflightForVersion
	runPreflightForVersion = func(_ context.Context, v splice.Version, needs types.LocalNetConfigMemory) types.PreflightReport {
		version, memory = v.Tag, needs
		return types.PreflightReport{SchemaVersion: types.SchemaVersion, OK: true}
	}
	t.Cleanup(func() { runPreflightForVersion = prev })

	rec, upOpts := createWithUp(t, createBody(t, types.CreateInstanceRequest{Name: "lab", ConfigYAML: labConfig}))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	nextUp(t, upOpts)
	v, err := splice.Resolve(configTag)
	if err != nil {
		t.Fatal(err)
	}
	if version != configTag || memory.GeneratedValidators != 2 || memory.MinBytes <= splice.MinMemoryFor(v) {
		t.Errorf("preflight ran for Splice %s with %+v", version, memory)
	}

	rec, upOpts = createWithUp(t, createBody(t, types.CreateInstanceRequest{Name: "plain", Version: configTag}))
	if rec.Code != http.StatusAccepted || version != configTag || memory != (types.LocalNetConfigMemory{}) {
		t.Errorf("status %d: a plain create needs %+v on Splice %s", rec.Code, memory, version)
	}
	nextUp(t, upOpts)
}

func TestCreate_NoHubReturns503(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, nil, Feature().Profiles)

	req := httptest.NewRequest(http.MethodPost, "/api/instances",
		strings.NewReader(`{"name":"demo"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
	var body httpjson.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "SSE_DISABLED" {
		t.Errorf("code = %q, want SSE_DISABLED", body.Code)
	}
}

func TestCreate_AcceptedReturns202WithEventsURL(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	hub := stream.New()
	defer hub.Close()
	handler := handleCreate(hub, Feature().Profiles)

	req := httptest.NewRequest(http.MethodPost, "/api/instances",
		strings.NewReader(`{"name":"democreate"}`))
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body: %s", rec.Code, rec.Body.String())
	}

	var resp types.CreateInstanceAccepted
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Instance != "democreate" {
		t.Errorf("instance = %q, want democreate", resp.Instance)
	}
	if resp.EventsURL != "/api/instances/democreate/events" {
		t.Errorf("events_url = %q, want /api/instances/democreate/events", resp.EventsURL)
	}

	jobs.Cancel("democreate")
	waitJobsDrain(t, time.Second)
}

func TestCreate_DuplicateNameReturns409(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()
	hub := stream.New()
	defer hub.Close()
	handler := handleCreate(hub, Feature().Profiles)

	origUp := runUp
	t.Cleanup(func() { runUp = origUp })
	runUp = func(ctx context.Context, _ progress.Progress, _ *UpOptions) int {
		<-ctx.Done()
		return exitcode.ExitUserError
	}

	req := httptest.NewRequest(http.MethodPost, "/api/instances",
		strings.NewReader(`{"name":"dupcreate"}`))
	rec1 := httptest.NewRecorder()
	handler(rec1, req)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("first POST status = %d, want 202", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/instances",
		strings.NewReader(`{"name":"dupcreate"}`))
	rec2 := httptest.NewRecorder()
	handler(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Errorf("second POST status = %d, want 409", rec2.Code)
	}
	var body httpjson.ErrorBody
	if err := json.Unmarshal(rec2.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "INSTANCE_CREATING" {
		t.Errorf("code = %q, want INSTANCE_CREATING", body.Code)
	}

	jobs.Cancel("dupcreate")
	waitJobsDrain(t, time.Second)
}

func TestCreate_UncuratedRunsPreflightGate(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	jobsReset()

	origResolve := resolveForGate
	resolveForGate = func(_ context.Context, requested string, allowUncurated bool) (splice.Version, bool) {
		if !allowUncurated {
			t.Fatalf("resolveForGate called with allowUncurated=false for %q", requested)
		}
		return splice.Version{Tag: requested, Major: "0.6"}, true
	}
	defer func() { resolveForGate = origResolve }()

	origPreflight := runPreflightForVersion
	runPreflightForVersion = func(_ context.Context, v splice.Version, _ types.LocalNetConfigMemory) types.PreflightReport {
		if v.Major != "0.6" {
			t.Errorf("preflight got Major %q, want the resolved 0.6", v.Major)
		}
		return types.PreflightReport{SchemaVersion: types.SchemaVersion, OK: false,
			ErrorCode: "DOCKER_MEMORY_LOW"}
	}
	defer func() { runPreflightForVersion = origPreflight }()

	hub := stream.New()
	defer hub.Close()
	handler := handleCreate(hub, Feature().Profiles)

	req := httptest.NewRequest(http.MethodPost, "/api/instances",
		strings.NewReader(`{"name":"unc","version":"0.6.99-rc.1","allow_uncurated":true}`))
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (gate must run for uncurated); body: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Preflight-Failed") != "1" {
		t.Errorf("missing X-Preflight-Failed header on uncurated gate failure")
	}
	if jobs.Active("unc") {
		t.Errorf("a bring-up goroutine was spawned despite the preflight gate failing")
	}
}

func TestInstanceEvents_StreamsBufferedEvents(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	hub.EnableBuffering(progress.TopicFor("alpha"), 32)

	prog := progress.NewSSEProgress(hub, "alpha", types.OperationUp)
	prog.Warn("first")
	prog.Warn("second")

	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		srv.URL+"/api/instances/alpha/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream prefix", ct)
	}

	buf := make([]byte, 1024)
	body := []byte{}
	for !bytes.Contains(body, []byte("second")) {
		n, err := resp.Body.Read(buf)
		body = append(body, buf[:n]...)
		if err != nil {
			break
		}
	}
	if !bytes.Contains(body, []byte("first")) || !bytes.Contains(body, []byte("second")) {
		t.Errorf("expected both events in body, got:\n%s", body)
	}
}

func TestInstanceEvents_InvalidName400(t *testing.T) {
	hub := stream.New()
	defer hub.Close()
	mux := http.NewServeMux()
	Mount(mux, hub, Feature().Profiles)

	req := httptest.NewRequest(http.MethodGet,
		"/api/instances/Invalid_Name/events", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for invalid DNS label", rec.Code)
	}
}

func waitJobsDrain(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		jobs.mu.Lock()
		empty := len(jobs.jobs) == 0
		jobs.mu.Unlock()
		if empty {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Log("warning: jobs registry didn't drain within timeout (may indicate leaked goroutine)")
}
