package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func fakePromHandler(t *testing.T, vals map[headline]float64) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query().Get("query")
		var v *float64
		for h, query := range summaryQueries {
			if query == q {
				if got, ok := vals[h]; ok {
					vv := got
					v = &vv
				}
				break
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if v == nil {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
			return
		}
		body := `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,` +
			strconv.Quote(strconv.FormatFloat(*v, 'f', -1, 64)) + `]}]}}`
		_, _ = w.Write([]byte(body))
	})
}

func TestScrapeMetrics_PopulatesLatencyBlock(t *testing.T) {
	srv := httptest.NewServer(fakePromHandler(t, map[headline]float64{
		headlineLedgerTPS:    12.5,
		headlineMediatorAvg:  0.100,
		headlineMediatorP50:  0.012,
		headlineMediatorP95:  0.045,
		headlineMediatorP99:  0.120,
		headlineHeapUsed:     1.5e9,
		headlinePostgresConn: 17,
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	report, err := scrapeMetrics(ctx, host, port, "")
	if err != nil {
		t.Fatalf("scrapeMetrics: %v", err)
	}
	if report.SchemaVersion != apitypes.SchemaVersion {
		t.Errorf("schema_version = %d, want %d", report.SchemaVersion, apitypes.SchemaVersion)
	}
	if report.Latency.AvgMs == nil || *report.Latency.AvgMs < 99.9 || *report.Latency.AvgMs > 100.1 {
		t.Errorf("avg = %v, want ~100 ms", report.Latency.AvgMs)
	}
	if report.Latency.P50Ms == nil || *report.Latency.P50Ms < 11.9 || *report.Latency.P50Ms > 12.1 {
		t.Errorf("p50 = %v, want ~12 ms", report.Latency.P50Ms)
	}
	if report.Latency.P95Ms == nil || *report.Latency.P95Ms < 44.9 || *report.Latency.P95Ms > 45.1 {
		t.Errorf("p95 = %v, want ~45 ms", report.Latency.P95Ms)
	}
	if report.Latency.P99Ms == nil || *report.Latency.P99Ms < 119.9 || *report.Latency.P99Ms > 120.1 {
		t.Errorf("p99 = %v, want ~120 ms", report.Latency.P99Ms)
	}
}

func TestScrapeMetrics_TransportFailureSurfacesError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())
	srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	report, err := scrapeMetrics(ctx, host, port, "")
	if err == nil {
		t.Fatalf("expected transport error when prometheus is unreachable, got report=%+v", report)
	}
	if report != nil {
		t.Errorf("expected nil report on transport failure, got %+v", report)
	}
}

func TestScrapeMetrics_EmptyButReachableIsNotError(t *testing.T) {
	srv := httptest.NewServer(fakePromHandler(t, map[headline]float64{}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	report, err := scrapeMetrics(ctx, host, port, "")
	if err != nil {
		t.Fatalf("empty-but-reachable prometheus should not error: %v", err)
	}
	if report == nil {
		t.Fatal("expected a (nil-fields) report, got nil")
	}
	if report.LedgerTPS != nil || report.Latency.P95Ms != nil {
		t.Errorf("expected nil headline fields on empty prometheus, got %+v", report)
	}
}

func TestPromQuery_DecodesPrometheusVectorObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"canton"},"value":[1780912963.012,"0.2605"]}]}}`))
	}))
	defer srv.Close()

	got, err := promQuery(context.Background(), srv.URL, "up")
	if err != nil {
		t.Fatalf("promQuery: %v", err)
	}
	if got == nil || *got < 0.2604 || *got > 0.2606 {
		t.Fatalf("promQuery = %v, want 0.2605", got)
	}
}

func TestPromQuery_TreatsNaNAsMissingSample(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1780912963.012,"NaN"]}]}}`))
	}))
	defer srv.Close()

	got, err := promQuery(context.Background(), srv.URL, "up")
	if err != nil {
		t.Fatalf("promQuery: %v", err)
	}
	if got != nil {
		t.Fatalf("promQuery NaN = %v, want nil", *got)
	}
}

func TestRenderMetricsText_IncludesLatencyAndGrafana(t *testing.T) {
	avg := 100.0
	p50 := 12.0
	p95 := 45.0
	p99 := 120.0
	tps := 12.5
	report := &metricsReport{
		SchemaVersion: apitypes.SchemaVersion,
		LedgerTPS:     &tps,
		Latency:       latencyReport{AvgMs: &avg, P50Ms: &p50, P95Ms: &p95, P99Ms: &p99},
		Dashboards:    dashboardsBlock{GrafanaURL: "http://localhost:3001/d/canton-localnet-v1"},
	}
	var buf bytes.Buffer
	renderMetricsText(&buf, "demo", "127.0.0.1", 9090, report)
	out := buf.String()
	for _, want := range []string{"Latency:", "avg", "p50", "p95", "p99",
		"Dashboards:", "Grafana", "http://localhost:3001/d/canton-localnet-v1"} {
		if !strings.Contains(out, want) {
			t.Errorf("text output missing %q\n%s", want, out)
		}
	}
}

func TestRenderMetricsText_OmitsPercentilesWhenAbsent(t *testing.T) {
	avg := 113.0
	report := &metricsReport{
		SchemaVersion: apitypes.SchemaVersion,
		Latency:       latencyReport{AvgMs: &avg},
	}
	var buf bytes.Buffer
	renderMetricsText(&buf, "demo", "127.0.0.1", 9090, report)
	out := buf.String()
	if !strings.Contains(out, "avg") || !strings.Contains(out, "113.00 ms") {
		t.Errorf("expected the avg row; got\n%s", out)
	}
	for _, unwanted := range []string{"p50", "p95", "p99"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("expected no %q row when percentiles are absent; got\n%s", unwanted, out)
		}
	}
}

func TestRenderMetricsText_GrafanaHintWhenObsOff(t *testing.T) {
	report := &metricsReport{SchemaVersion: apitypes.SchemaVersion}
	var buf bytes.Buffer
	renderMetricsText(&buf, "demo", "127.0.0.1", 9090, report)
	out := buf.String()
	if !strings.Contains(out, "Dashboards:") {
		t.Errorf("expected Dashboards section even when obs off; got\n%s", out)
	}
	if !strings.Contains(out, "enable observability profile") {
		t.Errorf("expected obs-off hint; got\n%s", out)
	}
}

func TestMetricsReport_JSONShape(t *testing.T) {
	avg, p50, p95, p99 := 0.5, 1.0, 2.0, 3.0
	report := &metricsReport{
		SchemaVersion: apitypes.SchemaVersion,
		Latency:       latencyReport{AvgMs: &avg, P50Ms: &p50, P95Ms: &p95, P99Ms: &p99},
		Dashboards:    dashboardsBlock{GrafanaURL: "http://localhost:3001/d/canton-localnet-v1"},
	}
	b, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	lat, ok := m["latency"].(map[string]any)
	if !ok {
		t.Fatalf("missing latency block; got %s", b)
	}
	for _, k := range []string{"avg_ms", "p50_ms", "p95_ms", "p99_ms"} {
		if _, ok := lat[k]; !ok {
			t.Errorf("latency.%s missing; got %s", k, b)
		}
	}
	dash, ok := m["dashboards"].(map[string]any)
	if !ok {
		t.Fatalf("missing dashboards block; got %s", b)
	}
	if dash["grafana_url"] != "http://localhost:3001/d/canton-localnet-v1" {
		t.Errorf("dashboards.grafana_url = %v, want canton-localnet deep link", dash["grafana_url"])
	}
}

func TestGrafanaURLFor(t *testing.T) {
	deps := stubDeps(t)
	deps.SharedGrafanaURL = func(context.Context, string) string { return "SHARED" }

	t.Run("per-instance-port", func(t *testing.T) {
		state := &registry.State{Ports: map[string]int{"grafana_ui": 3001}}
		got := grafanaURLFor(context.Background(), deps, state)
		want := "http://localhost:3001/d/canton-localnet-v1"
		if got != want {
			t.Errorf("grafanaURLFor = %q, want %q", got, want)
		}
	})
	t.Run("no-port-falls-back-to-shared", func(t *testing.T) {
		state := &registry.State{Ports: map[string]int{}}
		if got := grafanaURLFor(context.Background(), deps, state); got != "SHARED" {
			t.Errorf("grafanaURLFor with no grafana_ui = %q, want shared fallback", got)
		}
	})
	t.Run("zero-port-falls-back-to-shared", func(t *testing.T) {
		state := &registry.State{Ports: map[string]int{"grafana_ui": 0}}
		if got := grafanaURLFor(context.Background(), deps, state); got != "SHARED" {
			t.Errorf("grafanaURLFor with zero port = %q, want shared fallback", got)
		}
	})
}

func TestResolvePrometheusEndpoint_UsesRecordedRegistryPort(t *testing.T) {
	old := metricsContainersList
	metricsContainersList = func(context.Context, string) ([]containers.Info, error) {
		t.Fatal("should not probe docker when prometheus_ui is already recorded")
		return nil, nil
	}
	t.Cleanup(func() { metricsContainersList = old })

	state := &registry.State{
		Name:           "demo",
		ComposeProject: "demo",
		Ports:          map[string]int{"prometheus_ui": 19190},
	}
	host, port, _, err := resolvePrometheusEndpoint(context.Background(), stubDeps(t), state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("resolvePrometheusEndpoint: %v", err)
	}
	if host != "127.0.0.1" || port != 19190 {
		t.Fatalf("got %s:%d, want 127.0.0.1:19190", host, port)
	}
}

func TestResolvePrometheusEndpoint_MissingRegistryPortWithRunningContainer(t *testing.T) {
	old := metricsContainersList
	metricsContainersList = func(context.Context, string) ([]containers.Info, error) {
		return []containers.Info{{Service: "prometheus", State: "running"}}, nil
	}
	t.Cleanup(func() { metricsContainersList = old })

	state := &registry.State{
		Name:           "demo",
		ComposeProject: "demo",
		Ports:          map[string]int{},
	}
	_, _, _, err := resolvePrometheusEndpoint(context.Background(), stubDeps(t), state, "127.0.0.1", 0)
	if err == nil {
		t.Fatal("expected error when prometheus runs but port is not recorded")
	}
	msg := err.Error()
	if !strings.Contains(msg, "host port was not recorded") || !strings.Contains(msg, "restart the instance") {
		t.Fatalf("unexpected error: %v", err)
	}
}
