package doctor

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Lifecycle, Rank: 160, Summary: "check docker, ports, resources, host prereqs", New: func(feature.CLI) *cobra.Command { return Command(deps) }},
		},
		Screens: []feature.Screen{
			{Name: "doctor", Pages: []string{"/doctor"}, Routes: []string{"/api/doctor"}},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux, deps) },
	}
}
