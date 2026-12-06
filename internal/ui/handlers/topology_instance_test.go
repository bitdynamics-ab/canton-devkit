package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func instanceTopologyServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	MountInstanceTopology(mux, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func failureFor(name string) error {
	switch name {
	case "gone":
		return registry.ErrNotFound
	case "plain":
		return localnet.ErrNoTopology
	case "empty":
		return &check.UnknownSelectorError{Pattern: "declared.*"}
	case "broken":
		return errors.New("boom")
	}
	return nil
}

func TestTopologyVerify_PassesStrictnessAndReturnsTheReport(t *testing.T) {
	var got localnet.CheckRequest
	old := verifyTopologyFn
	t.Cleanup(func() { verifyTopologyFn = old })
	verifyTopologyFn = func(_ context.Context, name string, req localnet.CheckRequest) (apitypes.CheckReport, error) {
		got = req
		if err := failureFor(name); err != nil {
			return apitypes.CheckReport{}, err
		}
		return apitypes.CheckReport{SchemaVersion: apitypes.SchemaVersion, Target: apitypes.CheckTarget{Kind: "local", Name: name}, Overall: apitypes.CheckUnhealthy}, nil
	}
	srv := instanceTopologyServer(t)

	resp, err := http.Post(srv.URL+"/api/instances/lab/topology/verify", "application/json", strings.NewReader(`{"strict_vetting":true}`))
	if err != nil {
		t.Fatal(err)
	}
	var report apitypes.CheckReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %v", resp.StatusCode, err)
	}
	_ = resp.Body.Close()
	if report.Target.Name != "lab" || report.Overall != apitypes.CheckUnhealthy {
		t.Fatalf("report %+v", report)
	}
	if !got.StrictVetting || got.StrictBalances {
		t.Fatalf("request %+v", got)
	}

	resp, err = http.Post(srv.URL+"/api/instances/lab/topology/verify", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || got.StrictVetting {
		t.Fatalf("empty body: status %d, request %+v", resp.StatusCode, got)
	}

	for path, want := range map[string]int{
		"/api/instances/gone/topology/verify":   http.StatusNotFound,
		"/api/instances/plain/topology/verify":  http.StatusConflict,
		"/api/instances/empty/topology/verify":  http.StatusConflict,
		"/api/instances/broken/topology/verify": http.StatusInternalServerError,
		"/api/instances/Bad!/topology/verify":   http.StatusBadRequest,
	} {
		resp, err := http.Post(srv.URL+path, "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}

	resp, err = http.Post(srv.URL+"/api/instances/lab/topology/verify", "application/json", strings.NewReader(`{"strict":true}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field: status %d", resp.StatusCode)
	}
}

func TestInstanceTopology_ReturnsThePlanAndLastVerify(t *testing.T) {
	old := topologyStatusFn
	t.Cleanup(func() { topologyStatusFn = old })
	topologyStatusFn = func(name string) (apitypes.TopologyStatusResponse, error) {
		if err := failureFor(name); err != nil {
			return apitypes.TopologyStatusResponse{}, err
		}
		return apitypes.TopologyStatusResponse{
			SchemaVersion: apitypes.SchemaVersion,
			Instance:      name,
			Status:        "running",
			Plan:          &apitypes.TopologyPlan{},
			LastVerify:    &apitypes.CheckReport{Overall: apitypes.CheckHealthy},
		}, nil
	}
	srv := instanceTopologyServer(t)

	resp, err := http.Get(srv.URL + "/api/instances/lab/topology")
	if err != nil {
		t.Fatal(err)
	}
	var got apitypes.TopologyStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %v", resp.StatusCode, err)
	}
	_ = resp.Body.Close()
	if got.Instance != "lab" || got.Plan == nil || got.LastVerify == nil || got.LastVerify.Overall != apitypes.CheckHealthy {
		t.Fatalf("response %+v", got)
	}

	for path, want := range map[string]int{
		"/api/instances/gone/topology":   http.StatusNotFound,
		"/api/instances/plain/topology":  http.StatusConflict,
		"/api/instances/broken/topology": http.StatusInternalServerError,
	} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}
}
