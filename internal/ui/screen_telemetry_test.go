package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/app"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

type recordingSink map[string]bool

func (s recordingSink) Inc(chart, bucket string) { s[chart+" "+bucket] = true }
func (recordingSink) Persist()                   {}

func TestFrontend_EveryScreenIsCounted(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "shell", "routes.ts"))
	if err != nil {
		t.Fatalf("frontend/src/shell/routes.ts: %v", err)
	}
	requests := map[string]map[string]string{
		"/":         {"GET /api/instances/demo": "instances", "POST /api/instances/demo/snapshot": "backup", "POST /api/instances/restore": "backup"},
		"/doctor":   {"GET /api/doctor": "doctor"},
		"/wallet":   {"GET /api/instances/demo": "instances"},
		"/explorer": {"GET /api/instances/demo/contracts": "explorer"},
		"/dar":      {"GET /api/instances/demo/dar": "dar"},
		"/metrics":  {"GET /api/instances/demo/metrics/summary": "metrics"},
		"/tokens":   {"GET /api/tokens": "tokens"},
		"/agent":    {"GET /api/skills": "skills"},
	}

	screens := regexp.MustCompile(`\bto:\s*["']([^"']+)`).FindAllStringSubmatch(string(src), -1)
	if len(screens) == 0 {
		t.Fatal("frontend/src/shell/routes.ts: no NAV entries found")
	}
	for _, screen := range screens {
		if len(requests[screen[1]]) == 0 {
			t.Errorf("screen %s has no request here: add one, and its counter name to featureForPath in internal/ui/router.go", screen[1])
		}
	}

	mux := http.NewServeMux()
	app.Mount(mux, nil)
	for screen, counters := range requests {
		for request, want := range counters {
			method, path, _ := strings.Cut(request, " ")
			if _, pattern := mux.Handler(httptest.NewRequest(method, path, nil)); pattern == "" {
				t.Errorf("screen %s: %s is not a mounted route", screen, request)
			}
			got := featureForPath(method, path)
			if got != want {
				t.Errorf("screen %s: %s counts as %q, want %q", screen, request, got, want)
			}
		}
	}
}

func TestWithFeatureTelemetry_NeverRecordsURLValues(t *testing.T) {
	const userText = "private-user-value"
	surface, err := os.ReadFile(filepath.Join("..", "..", "SURFACE.txt"))
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`(?m)^(GET|POST|PUT|PATCH|DELETE) (/api/\S+)$`).FindAllStringSubmatch(string(surface), -1)
	if len(routes) == 0 {
		t.Fatal("SURFACE.txt: no API routes found")
	}
	segment := regexp.MustCompile(`\{[^}]+\}`)
	recorded := recordingSink{}
	telemetry.Install(recorded)
	t.Cleanup(func() { telemetry.Install(nil) })

	handler := withFeatureTelemetry(http.NotFoundHandler())
	for _, route := range routes {
		path := segment.ReplaceAllString(route[2], userText)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(route[1], path+"?name="+userText, nil))
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(route[1], path+"/"+userText, nil))
	}
	if len(recorded) == 0 {
		t.Fatal("no screen was recorded")
	}
	for counter := range recorded {
		if strings.Contains(counter, userText) {
			t.Errorf("counter %q contains a value from the URL", counter)
		}
	}
}
