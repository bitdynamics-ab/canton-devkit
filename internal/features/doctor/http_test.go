package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func doctorMux(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux, Deps{})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func stubCollectDoctor(t *testing.T, fn func(context.Context, Deps, doctorOptions) (types.PreflightReport, error)) {
	t.Helper()
	orig := doctorCollectFn
	doctorCollectFn = fn
	t.Cleanup(func() { doctorCollectFn = orig })
}

func TestHandleDoctor_OKReturnsReportWithDoctorOnlyChecks(t *testing.T) {
	var gotOpts doctorOptions
	stubCollectDoctor(t, func(_ context.Context, _ Deps, opts doctorOptions) (types.PreflightReport, error) {
		gotOpts = opts

		return types.PreflightReport{
			SchemaVersion: types.SchemaVersion,
			OK:            true,
			Sections: []types.PreflightSection{
				{Title: "System", Checks: []types.PreflightCheck{
					{Label: "Docker daemon", Result: "pass"},
					{Label: "Platform support", Result: "pass", Detail: "darwin/arm64 is a supported platform"},
				}},
				{Title: "Network", Checks: []types.PreflightCheck{
					{Label: "Ephemeral loopback ports", Result: "pass"},
				}},
			},
		}, nil
	})

	srv := doctorMux(t)
	resp, err := http.Get(srv.URL + "/api/doctor")
	if err != nil {
		t.Fatalf("GET /api/doctor: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var rep types.PreflightReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if rep.SchemaVersion != types.SchemaVersion {
		t.Errorf("schema_version = %d, want %d", rep.SchemaVersion, types.SchemaVersion)
	}
	if !rep.OK {
		t.Error("ok = false, want true")
	}

	labels := map[string]bool{}
	for _, sec := range rep.Sections {
		for _, c := range sec.Checks {
			labels[c.Label] = true
		}
	}
	if !labels["Platform support"] {
		t.Error("report missing doctor-only 'Platform support' check")
	}
	if !labels["Ephemeral loopback ports"] {
		t.Error("report missing doctor-only 'Ephemeral loopback ports' check")
	}

	if gotOpts.Version != "latest" {
		t.Errorf("collector Version = %q, want latest", gotOpts.Version)
	}
	if gotOpts.PortBase != 0 {
		t.Errorf("collector PortBase = %d, want 0 (ephemeral mode)", gotOpts.PortBase)
	}

	if rep.Summary == "" {
		t.Error("summary empty for all-pass report")
	}
}

func TestHandleDoctor_FailingHostStillReturns200(t *testing.T) {
	stubCollectDoctor(t, func(_ context.Context, _ Deps, _ doctorOptions) (types.PreflightReport, error) {
		return types.PreflightReport{
			SchemaVersion: types.SchemaVersion,
			OK:            false,
			ErrorCode:     preflight.ErrCodeMemoryLow,
			Summary:       "1 issue · 0 warnings — host is NOT ready",
			Sections: []types.PreflightSection{
				{Title: "Resources", Checks: []types.PreflightCheck{
					{Label: "Docker memory", Result: "fail", Detail: "too low",
						Remediation: []string{"raise Docker Desktop memory"}},
				}},
			},
		}, nil
	})

	srv := doctorMux(t)
	resp, err := http.Get(srv.URL + "/api/doctor")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (failing host is data)", resp.StatusCode)
	}
	var rep types.PreflightReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if rep.OK {
		t.Error("ok = true, want false")
	}
	if rep.ErrorCode != preflight.ErrCodeMemoryLow {
		t.Errorf("error_code = %q, want %q", rep.ErrorCode, preflight.ErrCodeMemoryLow)
	}

	if rep.Summary == "All checks passed — host is ready for `localnet up`" {
		t.Error("failing summary overwritten with all-pass line")
	}
}

func TestHandleDoctor_PortBaseQueryThreadsToCollector(t *testing.T) {
	var gotPortBase int
	stubCollectDoctor(t, func(_ context.Context, _ Deps, opts doctorOptions) (types.PreflightReport, error) {
		gotPortBase = opts.PortBase
		return types.PreflightReport{SchemaVersion: types.SchemaVersion, OK: true}, nil
	})

	srv := doctorMux(t)
	resp, err := http.Get(srv.URL + "/api/doctor?port_base=3975")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if gotPortBase != 3975 {
		t.Errorf("collector PortBase = %d, want 3975", gotPortBase)
	}
}

func TestHandleDoctor_BadPortBaseIs400(t *testing.T) {
	called := false
	stubCollectDoctor(t, func(_ context.Context, _ Deps, _ doctorOptions) (types.PreflightReport, error) {
		called = true
		return types.PreflightReport{}, nil
	})

	srv := doctorMux(t)
	resp, err := http.Get(srv.URL + "/api/doctor?port_base=notanint")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	if called {
		t.Error("collector ran despite invalid port_base")
	}
	var body httpjson.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if body.Code != httpjson.ErrCodeInvalidRequest {
		t.Errorf("code = %q, want %q", body.Code, httpjson.ErrCodeInvalidRequest)
	}

	if len(body.Remediation) == 0 {
		t.Error("port_base 400 carries no remediation hint; want one")
	}
}

func TestHandleDoctor_UnknownVersionIs400(t *testing.T) {
	called := false
	stubCollectDoctor(t, func(_ context.Context, _ Deps, _ doctorOptions) (types.PreflightReport, error) {
		called = true
		return types.PreflightReport{}, nil
	})

	srv := doctorMux(t)

	resp, err := http.Get(srv.URL + "/api/doctor?version=0.0.0-does-not-exist")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for unknown version", resp.StatusCode)
	}
	if called {
		t.Error("collector ran despite unknown version")
	}
}

func TestHandleDoctor_CollectorErrorIs500(t *testing.T) {
	stubCollectDoctor(t, func(_ context.Context, _ Deps, _ doctorOptions) (types.PreflightReport, error) {
		return types.PreflightReport{}, errors.New("catalogue read failed")
	})

	srv := doctorMux(t)
	resp, err := http.Get(srv.URL + "/api/doctor")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}

	var body httpjson.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Detail != "" {
		t.Errorf("detail = %q, want empty (no cause leak on 5xx)", body.Detail)
	}
}

func TestHandlePreflight_TakesTheMemoryOfAPlan(t *testing.T) {
	type call struct {
		version string
		needs   types.LocalNetConfigMemory
	}
	var calls []call
	orig := runPreflightFn
	t.Cleanup(func() { runPreflightFn = orig })
	runPreflightFn = func(_ context.Context, v splice.Version, needs types.LocalNetConfigMemory) types.PreflightReport {
		calls = append(calls, call{v.Tag, needs})
		return types.PreflightReport{SchemaVersion: types.SchemaVersion, OK: true}
	}
	srv := doctorMux(t)
	status := func(query string) (int, string) {
		t.Helper()
		resp, err := http.Get(srv.URL + "/api/preflight?" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body httpjson.ErrorBody
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body.Error
	}

	for query, want := range map[string]types.LocalNetConfigMemory{
		"version=0.10.4": {},
		"version=0.10.4&min_memory_bytes=9700000000&recommended_memory_bytes=13700000000": {MinBytes: 9_700_000_000, RecommendedBytes: 13_700_000_000},
	} {
		calls = nil
		if code, _ := status(query); code != http.StatusOK || len(calls) != 1 || calls[0] != (call{"0.10.4", want}) {
			t.Errorf("%s: status %d, preflight ran as %+v", query, code, calls)
		}
	}

	calls = nil
	for query, name := range map[string]string{
		"version=0.10.4&min_memory_bytes=8GB":        "min_memory_bytes",
		"version=0.10.4&recommended_memory_bytes=-1": "recommended_memory_bytes",
	} {
		if code, msg := status(query); code != http.StatusBadRequest || !strings.HasPrefix(msg, name+" must be a number of bytes") {
			t.Errorf("%s: status %d: %s", query, code, msg)
		}
	}
	if len(calls) != 0 {
		t.Errorf("preflight ran for a refused request: %+v", calls)
	}
}
