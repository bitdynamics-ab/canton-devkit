package observability

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestMountMetrics_RejectsMissingQuery(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, stubDeps(t))
	req := httptest.NewRequest(http.MethodGet,
		"/api/instances/demo/metrics", nil)
	req.SetPathValue("name", "demo")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "missing query") {
		t.Errorf("body should mention missing query; got %s", rec.Body.String())
	}
}

func TestMountMetrics_RejectsMalformedQuery(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, stubDeps(t))
	badQueries := []string{
		"up;rm -rf /",
		"up\nwhoami",
		"up`whoami`",
		"up$(whoami)",
		"up\x00null",
	}
	for _, q := range badQueries {
		t.Run(q, func(t *testing.T) {
			u := "/api/instances/demo/metrics?" + url.Values{"query": {q}}.Encode()
			req := httptest.NewRequest(http.MethodGet, u, nil)
			req.SetPathValue("name", "demo")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("query %q: status = %d, want 400", q, rec.Code)
			}
		})
	}
}

func TestMountMetrics_RejectsInvalidInstanceName(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, stubDeps(t))
	req := httptest.NewRequest(http.MethodGet,
		"/api/instances/UPPER_CASE/metrics?query=up", nil)
	req.SetPathValue("name", "UPPER_CASE")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for invalid DNS-label name", rec.Code)
	}
}

func TestMountMetricsSummary_RejectsInvalidInstanceName(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, stubDeps(t))
	req := httptest.NewRequest(http.MethodGet,
		"/api/instances/HASCAPS/metrics/summary", nil)
	req.SetPathValue("name", "HASCAPS")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for invalid DNS-label name", rec.Code)
	}
}

func TestMetrics_PromQLAllowlistAccepts_HappyPath(t *testing.T) {
	goodQueries := []string{
		"up",
		"rate(daml_participant_api_indexer_updates[5m])",
		`up{instance="demo"}`,
		"sum(jvm_memory_used_bytes{area=\"heap\"})",
		"histogram_quantile(0.95, sum(rate(x_bucket[5m])) by (le))",
	}
	for _, q := range goodQueries {
		if !promQueryRE.MatchString(q) {
			t.Errorf("PromQL %q rejected by allowlist; expected pass", q)
		}
	}
}

func TestMountMetricsSummary_ResponseShapeStable(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	mux := http.NewServeMux()
	Mount(mux, stubDeps(t))
	req := httptest.NewRequest(http.MethodGet,
		"/api/instances/nonexistent/metrics/summary", nil)
	req.SetPathValue("name", "nonexistent")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Errorf("body must be JSON; got %s", rec.Body.String())
	}
	if _, ok := body["code"]; !ok {
		t.Error("error response missing structured code")
	}
}

func TestMountMetricsSummary_ReportsSharedSchemaVersion(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("demo", "0.6.4")
	s.ComposeProject = "canton-demo"
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	storePromCache(s.ComposeProject, "127.0.0.1", 1, "", nil)
	t.Cleanup(func() {
		promCacheMu.Lock()
		delete(promCache, s.ComposeProject)
		promCacheMu.Unlock()
	})
	oldProxy := proxyPrometheusFn
	proxyPrometheusFn = func(context.Context, Deps, string, string) ([]byte, error) {
		return []byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"1"]}]}}`), nil
	}
	t.Cleanup(func() { proxyPrometheusFn = oldProxy })

	mux := http.NewServeMux()
	Mount(mux, stubDeps(t))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/instances/demo/metrics/summary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		SchemaVersion int `json:"schema_version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body must be JSON; got %s", rec.Body.String())
	}
	if body.SchemaVersion != apitypes.SchemaVersion {
		t.Errorf("schema_version = %d, want %d", body.SchemaVersion, apitypes.SchemaVersion)
	}
}

func TestGrafanaURLForState(t *testing.T) {
	ctx := context.Background()
	deps := stubDeps(t)
	deps.InstanceObservabilityEnabled = func(instance string) bool { return instance == "shared" }
	deps.SharedGrafanaURL = func(context.Context, string) string {
		return "http://127.0.0.1:3300/d/canton-localnet-v1?var-instance=shared"
	}
	if got := grafanaURLForState(ctx, deps, nil); got != "" {
		t.Errorf("nil state should yield empty url; got %q", got)
	}
	off := &registry.State{Name: "off", Ports: map[string]int{}}
	if got := grafanaURLForState(ctx, deps, off); got != "" {
		t.Errorf("obs-off should yield empty url; got %q", got)
	}
	on := &registry.State{Ports: map[string]int{"grafana_ui": 3001}}
	want := "http://localhost:3001/d/canton-localnet-v1"
	if got := grafanaURLForState(ctx, deps, on); got != want {
		t.Errorf("grafanaURLForState = %q, want %q", got, want)
	}

	shared := &registry.State{Name: "shared", Ports: map[string]int{}}
	want = "http://127.0.0.1:3300/d/canton-localnet-v1?var-instance=shared"
	if got := grafanaURLForState(ctx, deps, shared); got != want {
		t.Errorf("shared grafanaURLForState = %q, want %q", got, want)
	}
}

func TestSecondsToMs(t *testing.T) {
	if got := secondsToMs(nil); got != nil {
		t.Errorf("nil input should yield nil; got %v", *got)
	}
	v := 0.045
	got := secondsToMs(&v)
	if got == nil || *got < 44.9 || *got > 45.1 {
		t.Errorf("0.045s -> %v, want ~45ms", got)
	}
}

func TestSingleScalar_DecodesPrometheusVectorObject(t *testing.T) {
	oldProxy := proxyPrometheusFn
	proxyPrometheusFn = func(context.Context, Deps, string, string) ([]byte, error) {
		return []byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"canton"},"value":[1780912963.012,"0.2605"]}]}}`), nil
	}
	t.Cleanup(func() { proxyPrometheusFn = oldProxy })

	got, err := singleScalar(context.Background(), stubDeps(t), "canton-demo", "up")
	if err != nil {
		t.Fatalf("singleScalar: %v", err)
	}
	if got == nil || *got < 0.2604 || *got > 0.2606 {
		t.Fatalf("singleScalar = %v, want 0.2605", got)
	}
}

func TestSingleScalar_TreatsNaNAsMissingSample(t *testing.T) {
	oldProxy := proxyPrometheusFn
	proxyPrometheusFn = func(context.Context, Deps, string, string) ([]byte, error) {
		return []byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1780912963.012,"NaN"]}]}}`), nil
	}
	t.Cleanup(func() { proxyPrometheusFn = oldProxy })

	got, err := singleScalar(context.Background(), stubDeps(t), "canton-demo", "up")
	if err != nil {
		t.Fatalf("singleScalar: %v", err)
	}
	if got != nil {
		t.Fatalf("singleScalar NaN = %v, want nil", *got)
	}
}

func TestSingleScalar_PropagatesProxyError(t *testing.T) {
	oldProxy := proxyPrometheusFn
	want := errors.New("proxy failed")
	proxyPrometheusFn = func(context.Context, Deps, string, string) ([]byte, error) {
		return nil, want
	}
	t.Cleanup(func() { proxyPrometheusFn = oldProxy })

	if _, err := singleScalar(context.Background(), stubDeps(t), "canton-demo", "up"); !errors.Is(err, want) {
		t.Fatalf("singleScalar error = %v, want %v", err, want)
	}
}
