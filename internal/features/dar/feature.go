package dar

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature() feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 60, Summary: "upload, list, download, diff, and watch DAR files", New: func(c feature.CLI) *cobra.Command { return Command(c.ViaDPM) }},
		},
		Screens: []feature.Screen{
			{Name: "dar", Pages: []string{"/dar"}, Routes: []string{"/api/dar", "/api/instances/{name}/dar"}},
		},
		Mount: func(mux *http.ServeMux, h feature.HTTP) { Mount(mux, h.Hub) },
	}
}
