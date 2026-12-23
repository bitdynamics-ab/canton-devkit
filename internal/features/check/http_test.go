package check

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func get(t *testing.T, deps Deps, path string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux, deps)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHandleCheck_ReturnsTheReport(t *testing.T) {
	var got check.Request
	deps := Deps{CollectCheck: func(_ context.Context, name string, req check.Request) (types.CheckReport, error) {
		got = req
		switch name {
		case "gone":
			return types.CheckReport{}, registry.ErrNotFound
		case "typo":
			return types.CheckReport{}, &check.UnknownSelectorError{Pattern: "pqs"}
		case "empty":
			return types.CheckReport{}, check.ErrNothingSelected
		case "broken":
			return types.CheckReport{}, errors.New("two checks named host.docker")
		}
		return reportWith(name, passed), nil
	}}
	rec := get(t, deps, "/api/instances/demo/check?only=participant.alpha,ui.*&skip=ui.sv_ui")
	var report types.CheckReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status %d: %v\n%s", rec.Code, err, rec.Body)
	}
	if report.Target.Name != "demo" || report.Overall != types.CheckHealthy || report.SchemaVersion != types.SchemaVersion {
		t.Errorf("report %+v", report)
	}
	if !slices.Equal(got.Only, []string{"participant.alpha", "ui.*"}) || !slices.Equal(got.Skip, []string{"ui.sv_ui"}) {
		t.Errorf("request %+v", got)
	}
	for path, want := range map[string]struct {
		status int
		body   string
	}{
		"/api/instances/gone/check":   {http.StatusNotFound, "instance gone not registered"},
		"/api/instances/typo/check":   {http.StatusBadRequest, `no check matches \"pqs\"`},
		"/api/instances/empty/check":  {http.StatusBadRequest, "leave no check to run"},
		"/api/instances/Bad!/check":   {http.StatusBadRequest, "invalid instance name"},
		"/api/instances/broken/check": {http.StatusInternalServerError, "run the checks"},
	} {
		if rec := get(t, deps, path); rec.Code != want.status || !strings.Contains(rec.Body.String(), want.body) {
			t.Errorf("%s: %d %s, want %d %s", path, rec.Code, rec.Body, want.status, want.body)
		}
	}
}

func TestHandleCheck_FormatJUnit(t *testing.T) {
	deps := collecting(reportWith("lab", passed, failed))
	rec := get(t, deps, "/api/instances/lab/check?format=junit")
	var doc struct {
		Name     string `xml:"name,attr"`
		Failures int    `xml:"failures,attr"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil || rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/xml; charset=utf-8" {
		t.Fatalf("status %d, content type %q: %v\n%s", rec.Code, rec.Header().Get("Content-Type"), err, rec.Body)
	}
	if doc.Name != "canton-devkit check" || doc.Failures != 1 {
		t.Errorf("junit %+v", doc)
	}
	for format, want := range map[string]int{"json": http.StatusOK, "github": http.StatusBadRequest, "yaml": http.StatusBadRequest} {
		if rec := get(t, deps, "/api/instances/lab/check?format="+format); rec.Code != want {
			t.Errorf("format=%s: %d, want %d", format, rec.Code, want)
		}
	}
}
