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
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

type recordingSink map[string]bool

func (s recordingSink) Inc(chart, bucket string) { s[chart+" "+bucket] = true }
func (recordingSink) Persist()                   {}

func recordScreens(t *testing.T) recordingSink {
	t.Helper()
	recorded := recordingSink{}
	telemetry.Install(recorded)
	t.Cleanup(func() { telemetry.Install(nil) })
	return recorded
}

func apiRoutes(t *testing.T) []string {
	t.Helper()
	surface, err := os.ReadFile(filepath.Join("..", "..", "SURFACE.txt"))
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`(?m)^[A-Z]+ /api/\S+$`).FindAllString(string(surface), -1)
	if len(routes) == 0 {
		t.Fatal("SURFACE.txt: no API routes found")
	}
	return routes
}

func TestFrontend_EveryPageBelongsToAScreen(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "shell", "routes.ts"))
	if err != nil {
		t.Fatal(err)
	}
	inNav := map[string]bool{}
	for _, entry := range regexp.MustCompile(`\bto:\s*["']([^"']+)`).FindAllStringSubmatch(string(src), -1) {
		inNav[entry[1]] = true
	}
	if len(inNav) == 0 {
		t.Fatal("frontend/src/shell/routes.ts: no NAV entries found")
	}
	declared := map[string]telemetry.ScreenName{}
	for _, screen := range app.Screens() {
		for _, page := range screen.Pages {
			if other, ok := declared[page]; ok {
				t.Errorf("page %s belongs to both screen %s and screen %s", page, other, screen.Name)
			}
			declared[page] = screen.Name
			if !inNav[page] {
				t.Errorf("screen %s declares page %s, which frontend/src/shell/routes.ts does not have", screen.Name, page)
			}
		}
	}
	for page := range inNav {
		if declared[page] == "" {
			t.Errorf("page %s is never counted: add it to Pages of a Screen in the feature.go that owns it", page)
		}
	}
}

func TestScreens_EveryDeclaredRouteIsMounted(t *testing.T) {
	routes := apiRoutes(t)
	owner := map[string]telemetry.ScreenName{}
	for _, screen := range app.Screens() {
		if len(screen.Routes) == 0 {
			t.Errorf("screen %s declares no routes, so it is never counted", screen.Name)
		}
		for _, declared := range screen.Routes {
			if other, ok := owner[declared]; ok {
				t.Errorf("route %s belongs to both screen %s and screen %s", declared, other, screen.Name)
			}
			owner[declared] = screen.Name
			mounted := false
			for _, route := range routes {
				_, path, _ := strings.Cut(route, " ")
				mounted = mounted || isUnder(path, declared)
			}
			if !mounted {
				t.Errorf("screen %s declares %s, which no feature mounts", screen.Name, declared)
			}
		}
	}
}

func TestScreenTelemetry_CountsTheScreenThatOwnsTheRoute(t *testing.T) {
	cases := map[string]telemetry.ScreenName{
		"GET /api/dar/watch/events":               "dar",
		"GET /api/doctor":                         "doctor",
		"GET /api/skills":                         "skills",
		"GET /api/tokens":                         "tokens",
		"POST /api/tokens/RTK/mint":               "tokens",
		"GET /api/instances":                      "instances",
		"GET /api/instances/demo":                 "instances",
		"GET /api/instances/restore":              "instances",
		"POST /api/instances/demo/down":           "instances",
		"GET /api/instances/demo/validators":      "instances",
		"GET /api/instances/demo/app-config":      "instances",
		"GET /api/instances/demo/dar":             "dar",
		"GET /api/instances/demo/dar/abc/inspect": "dar",
		"GET /api/instances/demo/contracts":       "explorer",
		"GET /api/instances/demo/contracts/abc":   "explorer",
		"GET /api/instances/demo/transactions":    "explorer",
		"GET /api/instances/demo/metrics/summary": "metrics",
		"POST /api/instances/demo/snapshot":       "backup",
		"POST /api/instances/restore":             "backup",
		"GET /api/preflight":                      "",
		"GET /api/parties":                        "",
		"GET /api/splice/versions":                "",
		"GET /api/unknown":                        "",
		"GET /":                                   "",
	}
	mux := http.NewServeMux()
	app.Mount(mux, stream.New())
	mux.HandleFunc("/api/", apiNotFound)
	mux.Handle("/", http.NotFoundHandler())
	for request, want := range cases {
		method, path, _ := strings.Cut(request, " ")
		_, pattern := mux.Handler(httptest.NewRequest(method, path, nil))
		if screen, _ := screenForPattern(app.Screens(), pattern); screen.Name != want {
			t.Errorf("%s counts as %q, want %q", request, screen.Name, want)
		}
	}
}

func TestScreenTelemetry_RecordsAndPassesThrough(t *testing.T) {
	recorded := recordScreens(t)
	mux := http.NewServeMux()
	served := 0
	serve := func(w http.ResponseWriter, _ *http.Request) {
		served++
		w.WriteHeader(http.StatusTeapot)
	}
	mux.HandleFunc("GET /api/widgets/{name}", serve)
	mux.HandleFunc("GET /api/widgetsmith", serve)
	handler := withScreenTelemetry(mux, []feature.Screen{{Name: "widgets", Routes: []string{"/api/widgets"}}})

	get := func(path string) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusTeapot {
			t.Errorf("GET %s = %d, want the handler's %d", path, rec.Code, http.StatusTeapot)
		}
	}
	get("/api/widgetsmith")
	if len(recorded) != 0 {
		t.Errorf("a route no screen declares recorded %v", recorded)
	}
	get("/api/widgets/demo")
	if !recorded["dpm/ui_feature widgets"] || len(recorded) != 1 {
		t.Errorf("recorded %v, want only dpm/ui_feature widgets", recorded)
	}
	if served != 2 {
		t.Errorf("handler ran %d times, want 2", served)
	}
}

func TestScreenTelemetry_NeverRecordsURLValues(t *testing.T) {
	const userText = "private-user-value"
	recorded := recordScreens(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", http.NotFound)
	for _, route := range apiRoutes(t) {
		mux.HandleFunc(route, http.NotFound)
	}
	handler := withScreenTelemetry(mux, app.Screens())
	segment := regexp.MustCompile(`\{[^}]+\}`)
	for _, route := range apiRoutes(t) {
		method, path, _ := strings.Cut(segment.ReplaceAllString(route, userText), " ")
		for _, target := range []string{path + "?name=" + userText, path + "/" + userText} {
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, target, nil))
		}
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
