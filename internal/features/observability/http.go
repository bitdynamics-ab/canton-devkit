package observability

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

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func Mount(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/instances/{name}/metrics", handleMetricsQuery(deps))
	mux.HandleFunc("GET /api/instances/{name}/metrics/summary", handleMetricsSummary(deps))
	mux.HandleFunc("GET /api/instances/{name}/metrics/range", handleMetricsRange(deps))
}

const metricsTimeout = 10 * time.Second

const maxQueryLen = 4096

var promQueryRE = regexp.MustCompile(`^[a-zA-Z0-9_{}\[\]:".,= \-+*/()<>!^]+$`)

func handleMetricsQuery(deps Deps) http.HandlerFunc {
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
		body, err := proxyPrometheus(ctx, deps, state.ComposeProject, "/api/v1/query?"+url.Values{"query": {query}}.Encode())
		if err != nil {
			if errors.Is(err, errPrometheusNotRunning) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"OBSERVABILITY_PROFILE_OFF",
					"observability profile not running for instance "+name,
					"enable it without a restart: `"+invocation.Name()+" localnet observability enable --name "+name+"` "+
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

func handleMetricsRange(deps Deps) http.HandlerFunc {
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

		body, err := proxyPrometheus(ctx, deps, state.ComposeProject, path)
		if err != nil {
			if errors.Is(err, errPrometheusNotRunning) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"OBSERVABILITY_PROFILE_OFF",
					"observability profile not running for instance "+name,
					"enable it without a restart: `"+invocation.Name()+" localnet observability enable --name "+name+"` "+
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

func handleMetricsSummary(deps Deps) http.HandlerFunc {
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

		scope := promScopeFor(ctx, deps, state.ComposeProject)

		out := map[string]*float64{}
		queries := summaryQueriesFor(scope)
		type res struct {
			k headline
			v *float64
		}
		ch := make(chan res, len(queries))
		for k, q := range queries {
			go func(k headline, q string) {
				v, _ := singleScalar(ctx, deps, state.ComposeProject, q)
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
			if _, err := proxyPrometheus(ctx, deps, state.ComposeProject, "/api/v1/query?query=up"); errors.Is(err, errPrometheusNotRunning) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"OBSERVABILITY_PROFILE_OFF",
					"observability profile not running for instance "+name,
					"enable it without a restart: `"+invocation.Name()+" localnet observability enable --name "+name+"` "+
						"(or the Web UI Metrics screen's \"Enable observability now\" button)")
				return
			}
		}
		latency := map[string]*float64{
			"avg_ms": secondsToMs(out[string(headlineMediatorAvg)]),
			"p50_ms": secondsToMs(out[string(headlineMediatorP50)]),
			"p95_ms": secondsToMs(out[string(headlineMediatorP95)]),
			"p99_ms": secondsToMs(out[string(headlineMediatorP99)]),
		}
		dashboards := map[string]string{
			"grafana_url": grafanaURLForState(ctx, deps, state),
		}
		httpjson.WriteJSON(w, http.StatusOK, map[string]any{
			"schema_version": apitypes.SchemaVersion,
			"instance":       name,
			"scope":          scope,
			"metrics":        out,
			"latency":        latency,
			"dashboards":     dashboards,
		})
	}
}

func promScopeFor(ctx context.Context, deps Deps, project string) string {
	_, _, _ = discoverPrometheus(ctx, deps, project)
	return lookupPromScope(project)
}

func grafanaURLForState(ctx context.Context, deps Deps, state *registry.State) string {
	if state == nil {
		return ""
	}
	port, ok := state.Ports["grafana_ui"]
	if ok && port > 0 {
		return fmt.Sprintf("http://localhost:%d/d/%s", port, grafanaDashboardUID)
	}
	if !deps.InstanceObservabilityEnabled(state.Name) {
		return ""
	}
	return deps.SharedGrafanaURL(ctx, state.Name)
}

func secondsToMs(v *float64) *float64 {
	if v == nil {
		return nil
	}
	ms := *v * 1000
	return &ms
}

func proxyPrometheus(ctx context.Context, deps Deps, project, path string) ([]byte, error) {
	host, port, err := discoverPrometheus(ctx, deps, project)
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

func discoverPrometheus(ctx context.Context, deps Deps, project string) (string, int, error) {
	if host, port, err, ok := lookupPromCache(project); ok {
		return host, port, err
	}
	if st, err := registry.LookupByComposeProject(project); err == nil {
		if deps.InstanceObservabilityEnabled(st.Name) {
			if h, p, e := deps.SharedPrometheusEndpoint(ctx); e == nil {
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
	storePromCache(project, "127.0.0.1", port, "", nil)
	return "127.0.0.1", port, nil
}

const promCacheTTL = 5 * time.Second

type promCacheEntry struct {
	host    string
	port    int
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

func singleScalar(ctx context.Context, deps Deps, project, query string) (*float64, error) {
	body, err := proxyPrometheusFn(ctx, deps, project,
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
