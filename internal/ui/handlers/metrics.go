package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/metricsq"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

// MountMetrics wires the metrics Web UI face: a per-instance Prometheus
// passthrough so the browser doesn't scrape Prometheus directly (avoids CORS,
// lets the handler enforce auth later). Returns 503 with a structured envelope
// when the observability profile isn't running. Shares scrape config + PromQL
// grammar with `dpm localnet metrics` (CLI ↔ Web UI parity).
func MountMetrics(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/metrics", handleMetricsQuery())
	mux.HandleFunc("GET /api/instances/{name}/metrics/summary", handleMetricsSummary())
	mux.HandleFunc("GET /api/instances/{name}/metrics/range", handleMetricsRange())
}

// metricsTimeout matches the CLI's per-call timeout.
const metricsTimeout = 10 * time.Second

// maxQueryLen bounds PromQL input before the regex, guarding against
// catastrophic backtracking (largest panel we ship is ~280 bytes).
const maxQueryLen = 4096

// promQueryRE allows only PromQL grammar, blocking shell metachars and
// request-smuggling before the string reaches url.QueryEscape.
var promQueryRE = regexp.MustCompile(`^[a-zA-Z0-9_{}\[\]:".,= \-+*/()<>!^]+$`)

func handleMetricsQuery() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		query := r.URL.Query().Get("query")
		if query == "" {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"missing query parameter",
				"pass ?query=<PromQL> — e.g. ?query=up")
			return
		}
		if len(query) > maxQueryLen {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"query exceeds maximum length",
				fmt.Sprintf("query must be <= %d bytes", maxQueryLen))
			return
		}
		if !promQueryRE.MatchString(query) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"query contains disallowed characters",
				"PromQL grammar only — alphanumeric + operators + braces")
			return
		}

		state, err := registry.Read(name)
		if err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					httpjson.ErrCodeNotFound,
					"instance "+name+" not registered")
				return
			}
			httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), metricsTimeout)
		defer cancel()
		body, err := proxyPrometheus(ctx, state.ComposeProject, "/api/v1/query?"+url.Values{"query": {query}}.Encode())
		if err != nil {
			if errors.Is(err, errPrometheusNotRunning) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"OBSERVABILITY_PROFILE_OFF",
					"observability profile not running for instance "+name,
					"enable it without a restart: `dpm localnet observability enable --name "+name+"` "+
						"(or the Web UI Metrics screen's \"Enable observability now\" button)")
				return
			}
			httpjson.WriteErrorWithCode(w, http.StatusBadGateway,
				"PROMETHEUS_PROXY_FAILED",
				"failed to query prometheus",
				err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	}
}

// handleMetricsRange wraps Prometheus's /api/v1/query_range verbatim. step
// defaults to window/60 (~60 samples) when unset. Same
// OBSERVABILITY_PROFILE_OFF semantics as the other endpoints.
func handleMetricsRange() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		q := r.URL.Query().Get("query")
		if len(q) > maxQueryLen {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"query exceeds maximum length",
				fmt.Sprintf("query must be <= %d bytes", maxQueryLen))
			return
		}
		if q == "" || !promQueryRE.MatchString(q) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"missing or invalid query parameter",
				"pass ?query=<PromQL> using the standard PromQL grammar")
			return
		}
		windowStr := r.URL.Query().Get("window")
		if windowStr == "" {
			windowStr = "1h"
		}
		window, err := time.ParseDuration(windowStr)
		if err != nil || window < time.Minute || window > 24*time.Hour {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid window",
				"window must be a duration between 1m and 24h (e.g. 5m, 1h, 24h)")
			return
		}
		stepStr := r.URL.Query().Get("step")
		var step time.Duration
		if stepStr != "" {
			step, err = time.ParseDuration(stepStr)
			if err != nil || step < 5*time.Second || step > time.Hour {
				httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
					httpjson.ErrCodeInvalidRequest,
					"invalid step",
					"step must be a duration between 5s and 1h (e.g. 10s, 1m)")
				return
			}
		} else {
			step = window / 60
			if step < 5*time.Second {
				step = 5 * time.Second
			}
		}

		state, err := registry.Read(name)
		if err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					httpjson.ErrCodeNotFound,
					"instance "+name+" not registered")
				return
			}
			httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), metricsTimeout)
		defer cancel()

		now := time.Now()
		path := "/api/v1/query_range" +
			"?query=" + url.QueryEscape(q) +
			"&start=" + strconv.FormatInt(now.Add(-window).Unix(), 10) +
			"&end=" + strconv.FormatInt(now.Unix(), 10) +
			"&step=" + strconv.FormatFloat(step.Seconds(), 'f', -1, 64) + "s"

		body, err := proxyPrometheus(ctx, state.ComposeProject, path)
		if err != nil {
			if errors.Is(err, errPrometheusNotRunning) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"OBSERVABILITY_PROFILE_OFF",
					"observability profile not running for instance "+name,
					"enable it without a restart: `dpm localnet observability enable --name "+name+"` "+
						"(or the Web UI Metrics screen's \"Enable observability now\" button)")
				return
			}
			httpjson.WriteError(w, http.StatusBadGateway, "prometheus query_range", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	}
}

// handleMetricsSummary returns the same headline summary the CLI's
// `dpm localnet metrics --format json` prints, from the shared metricsq set.
func handleMetricsSummary() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		state, err := registry.Read(name)
		if err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					httpjson.ErrCodeNotFound,
					"instance "+name+" not registered")
				return
			}
			httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), metricsTimeout)
		defer cancel()

		// Scope to this instance on the shared stack, "" on the per-instance
		// fallback. Resolved from the SAME cached discovery the fan-out uses
		// so scope and endpoint can't disagree; the frontend mirrors it.
		scope := promScopeFor(ctx, state.ComposeProject)

		out := map[string]*float64{}
		queries := metricsq.SummaryQueriesFor(scope)
		type res struct {
			k metricsq.Headline
			v *float64
		}
		ch := make(chan res, len(queries))
		for k, q := range queries {
			go func(k metricsq.Headline, q string) {
				v, _ := singleScalar(ctx, state.ComposeProject, q)
				ch <- res{k, v}
			}(k, q)
		}
		anyFound := false
		for range queries {
			r := <-ch
			if r.v != nil {
				out[string(r.k)] = r.v
				anyFound = true
			}
		}
		if !anyFound {
			// No data from any query — probe `up` to distinguish "obs off"
			// (structured code for the CTA) from a genuinely empty instance.
			if _, err := proxyPrometheus(ctx, state.ComposeProject, "/api/v1/query?query=up"); errors.Is(err, errPrometheusNotRunning) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"OBSERVABILITY_PROFILE_OFF",
					"observability profile not running for instance "+name,
					"enable it without a restart: `dpm localnet observability enable --name "+name+"` "+
						"(or the Web UI Metrics screen's \"Enable observability now\" button)")
				return
			}
		}
		// avg_ms is the always-computable mean; percentiles are nil on Splice
		// 0.6.4 (no finite histogram buckets). Same ms scaling as the CLI.
		latency := map[string]*float64{
			"avg_ms": secondsToMs(out[string(metricsq.HeadlineMediatorAvg)]),
			"p50_ms": secondsToMs(out[string(metricsq.HeadlineMediatorP50)]),
			"p95_ms": secondsToMs(out[string(metricsq.HeadlineMediatorP95)]),
			"p99_ms": secondsToMs(out[string(metricsq.HeadlineMediatorP99)]),
		}
		dashboards := map[string]string{
			"grafana_url": grafanaURLForState(ctx, state),
		}
		httpjson.WriteJSON(w, http.StatusOK, map[string]any{
			"schema_version": 1,
			"instance":       name,
			// scope is the instance label the frontend filters chart queries by;
			// "" (per-instance Prometheus) leaves them unscoped.
			"scope":      scope,
			"metrics":    out,
			"latency":    latency,
			"dashboards": dashboards,
		})
	}
}

// promScopeFor reports the instance label to filter queries by, read from the
// SAME cached discovery the chart queries use rather than re-resolving. This
// closes a skew window: an independent lookup could report scope=name while
// the cached endpoint still points at the per-instance Prometheus for a TTL,
// transiently filtering charts against series that lack the label.
func promScopeFor(ctx context.Context, project string) string {
	_, _, _ = discoverPrometheus(ctx, project)
	return lookupPromScope(project)
}

// grafanaDashboardUID mirrors the CLI's constant so both surfaces deep-link
// to the same view. See assets/grafana/dashboards/canton-localnet.json.
const grafanaDashboardUID = "canton-localnet-v1"

// sharedGrafanaURLForUI mirrors the CLI seam so tests can exercise shared
// observability without invoking Docker port discovery.
var sharedGrafanaURLForUI = localnet.SharedGrafanaURL

// grafanaURLForState deep-links to the per-instance dashboard when present,
// otherwise to the host-shared Grafana filtered to this instance.
func grafanaURLForState(ctx context.Context, state *registry.State) string {
	if state == nil {
		return ""
	}
	port, ok := state.Ports["grafana_ui"]
	if ok && port > 0 {
		return fmt.Sprintf("http://localhost:%d/d/%s", port, grafanaDashboardUID)
	}
	if !localnet.InstanceObservabilityEnabled(state.Name) {
		return ""
	}
	return sharedGrafanaURLForUI(ctx, state.Name)
}

// secondsToMs converts seconds to milliseconds, nil-safe so "no sample" stays
// distinct from "0 ms".
func secondsToMs(v *float64) *float64 {
	if v == nil {
		return nil
	}
	ms := *v * 1000
	return &ms
}

// proxyPrometheus does the HTTP call against the per-instance prometheus
// container. Returns errPrometheusNotRunning when none is present so the
// caller can map to OBSERVABILITY_PROFILE_OFF. The body is capped at 16 MiB
// (well above a 24h×5s×50-series ~6 MiB response) so a runaway can't OOM us.
func proxyPrometheus(ctx context.Context, project, path string) ([]byte, error) {
	host, port, err := discoverPrometheus(ctx, project)
	if err != nil {
		return nil, err
	}
	u := "http://" + host + ":" + strconv.Itoa(port) + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: metricsTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	const maxBody = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("prometheus response exceeded %d bytes", maxBody)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	return body, nil
}

// discoverPrometheus resolves the per-instance Prometheus host:port, cached
// for 5s so the Metrics screen's 9-chart 5s polling doesn't fire 9 `docker
// compose ps` per second per instance.
func discoverPrometheus(ctx context.Context, project string) (string, int, error) {
	if host, port, err, ok := lookupPromCache(project); ok {
		return host, port, err
	}
	// Shared host-level stack first; falls through to per-instance below.
	if st, err := registry.LookupByComposeProject(project); err == nil {
		if localnet.InstanceObservabilityEnabled(st.Name) {
			if h, p, e := localnet.SharedPrometheusEndpoint(ctx); e == nil {
				// scope = instance name: the shared Prometheus scrapes every
				// instance, so headlines/charts must filter to one.
				storePromCache(project, h, p, st.Name, nil)
				return h, p, nil
			}
		}
	}
	infos, err := containers.List(ctx, project)
	if err != nil {
		return "", 0, err
	}
	running := false
	for _, c := range infos {
		if c.Service == "prometheus" {
			running = true
			break
		}
	}
	if !running {
		// Cache the negative too — obs-off screens hammer this just as hard.
		storePromCache(project, "", 0, "", errPrometheusNotRunning)
		return "", 0, errPrometheusNotRunning
	}
	st, err := registry.LookupByComposeProject(project)
	if err != nil {
		return "", 0, fmt.Errorf("discover prometheus: %w", err)
	}
	port, ok := st.Ports["prometheus_ui"]
	if !ok || port == 0 {
		storePromCache(project, "", 0, "", errPrometheusNotRunning)
		return "", 0, errPrometheusNotRunning
	}
	// Per-instance Prometheus holds only this instance — no scope filter.
	storePromCache(project, "127.0.0.1", port, "", nil)
	return "127.0.0.1", port, nil
}

// promCacheTTL matches the polling interval so a stopped Prometheus surfaces
// within one tick.
const promCacheTTL = 5 * time.Second

type promCacheEntry struct {
	host string
	port int
	// scope is the instance label to filter by (shared stack) or "" (per-
	// instance), stored so promScopeFor reads the same cached decision.
	scope   string
	err     error
	expires time.Time
}

var (
	promCacheMu sync.Mutex
	promCache   = map[string]promCacheEntry{}
)

func lookupPromCache(project string) (host string, port int, err error, ok bool) {
	promCacheMu.Lock()
	defer promCacheMu.Unlock()
	e, found := promCache[project]
	if !found || time.Now().After(e.expires) {
		return "", 0, nil, false
	}
	return e.host, e.port, e.err, true
}

// lookupPromScope returns the cached discovery's scope label, or "" for the
// per-instance path or a missing/expired entry.
func lookupPromScope(project string) string {
	promCacheMu.Lock()
	defer promCacheMu.Unlock()
	e, found := promCache[project]
	if !found || time.Now().After(e.expires) {
		return ""
	}
	return e.scope
}

func storePromCache(project, host string, port int, scope string, err error) {
	promCacheMu.Lock()
	defer promCacheMu.Unlock()
	promCache[project] = promCacheEntry{
		host:    host,
		port:    port,
		scope:   scope,
		err:     err,
		expires: time.Now().Add(promCacheTTL),
	}
}

var errPrometheusNotRunning = errors.New("prometheus container not present in compose project")

var proxyPrometheusFn = proxyPrometheus

func singleScalar(ctx context.Context, project, query string) (*float64, error) {
	body, err := proxyPrometheusFn(ctx, project,
		"/api/v1/query?"+url.Values{"query": {query}}.Encode())
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Status string `json:"status"`
		Data   struct {
			Result []struct {
				Value []any `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	if parsed.Status != "success" || len(parsed.Data.Result) == 0 {
		return nil, nil
	}
	entry := parsed.Data.Result[0].Value
	if len(entry) < 2 {
		return nil, nil
	}
	s, ok := entry[1].(string)
	if !ok {
		return nil, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, nil
	}
	return &v, nil
}
