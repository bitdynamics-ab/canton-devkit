package observability

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 80, Summary: "inspect observability endpoints and metrics state", New: func(feature.CLI) *cobra.Command { return MetricsCommand(deps) }},
			{Section: feature.Developing, Rank: 90, Summary: "enable, disable, or inspect Prometheus + Grafana sidecars", New: func(feature.CLI) *cobra.Command { return Command(deps) }},
		},
		Screens: []feature.Screen{
			{Name: "metrics", Pages: []string{"/metrics"}, Routes: []string{"/api/instances/{name}/metrics"}},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux, deps) },
	}
}
