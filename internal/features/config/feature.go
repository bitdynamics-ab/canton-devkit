package config

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 15, Summary: "validate, plan and scaffold LocalNet config files; verify, show and export the config of an instance", New: func(feature.CLI) *cobra.Command { return Command(deps) }},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux, deps) },
	}
}
