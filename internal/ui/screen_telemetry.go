package ui

import (
	"net/http"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

func withScreenTelemetry(mux *http.ServeMux, screens []feature.Screen) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		if screen, ok := screenForPattern(screens, pattern); ok {
			telemetry.RecordScreen(screen.Name)
		}
		mux.ServeHTTP(w, r)
	})
}

func screenForPattern(screens []feature.Screen, pattern string) (feature.Screen, bool) {
	_, path, _ := strings.Cut(pattern, " ")
	var owner feature.Screen
	longest := 0
	for _, screen := range screens {
		for _, route := range screen.Routes {
			if len(route) > longest && isUnder(path, route) {
				owner, longest = screen, len(route)
			}
		}
	}
	return owner, longest > 0
}

func isUnder(path, route string) bool {
	rest, ok := strings.CutPrefix(path, route)
	return ok && (rest == "" || rest[0] == '/')
}
