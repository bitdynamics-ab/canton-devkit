package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func TestCheck_ReturnsTheReport(t *testing.T) {
	var got localnet.CheckRequest
	old := collectCheckFn
	t.Cleanup(func() { collectCheckFn = old })
	collectCheckFn = func(_ context.Context, name string, o localnet.CheckRequest) (apitypes.CheckReport, error) {
		got = o
		switch name {
		case "gone":
			return apitypes.CheckReport{}, registry.ErrNotFound
		case "typo":
			return apitypes.CheckReport{}, &check.UnknownSelectorError{Pattern: "pqs"}
		}
		return apitypes.CheckReport{SchemaVersion: apitypes.SchemaVersion, Target: apitypes.CheckTarget{Kind: "local", Name: name}, Overall: apitypes.CheckHealthy}, nil
	}
	mux := http.NewServeMux()
	MountCheck(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + "/api/instances/demo/check?only=participant.alpha,ui.*&skip=ui.sv_ui")
	if err != nil {
		t.Fatal(err)
	}
	var report apitypes.CheckReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %v", resp.StatusCode, err)
	}
	_ = resp.Body.Close()
	if report.Target.Name != "demo" || report.Overall != apitypes.CheckHealthy {
		t.Fatalf("report %+v", report)
	}
	if !slices.Equal(got.Only, []string{"participant.alpha", "ui.*"}) || !slices.Equal(got.Skip, []string{"ui.sv_ui"}) {
		t.Fatalf("options %+v", got)
	}
	for path, want := range map[string]int{
		"/api/instances/gone/check": http.StatusNotFound,
		"/api/instances/typo/check": http.StatusBadRequest,
		"/api/instances/Bad!/check": http.StatusBadRequest,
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
