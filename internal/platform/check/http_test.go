package check

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func TestSelectors(t *testing.T) {
	if got := Selectors([]string{"participant.alpha, ui.*", " host.docker ,", ""}); !slices.Equal(got, []string{"participant.alpha", "ui.*", "host.docker"}) {
		t.Errorf("selectors = %q", got)
	}
	if got := Selectors(nil); got != nil {
		t.Errorf("no values = %q", got)
	}
}

func TestRespond(t *testing.T) {
	report := types.CheckReport{Target: types.CheckTarget{Kind: "local", Name: "lab"}, Results: []types.CheckResult{{ID: "host.docker", Status: types.CheckPass}}}
	for query, want := range map[string]struct {
		status      int
		contentType string
		body        string
	}{
		"":               {http.StatusOK, "application/json", `"id": "host.docker"`},
		"?format=json":   {http.StatusOK, "application/json", `"id": "host.docker"`},
		"?format=junit":  {http.StatusOK, "application/xml; charset=utf-8", `<testsuites name="lab checks"`},
		"?format=github": {http.StatusBadRequest, "application/json", "format must be json or junit (got github)"},
	} {
		w := httptest.NewRecorder()
		if format, ok := ResponseFormat(w, httptest.NewRequest(http.MethodGet, "/check"+query, nil)); ok {
			Respond(w, format, "lab checks", report)
		}
		if w.Code != want.status || w.Header().Get("Content-Type") != want.contentType || !strings.Contains(w.Body.String(), want.body) {
			t.Errorf("%q: status %d, content type %q\n%s", query, w.Code, w.Header().Get("Content-Type"), w.Body)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%q: Cache-Control = %q", query, w.Header().Get("Cache-Control"))
		}
	}
}
