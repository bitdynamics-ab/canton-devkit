package config

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 15, Summary: "validate, plan and scaffold LocalNet config files; apply, verify, show and export the config of an instance", New: func(feature.CLI) *cobra.Command { return Command(deps) }},
		},
		Mount: func(mux *http.ServeMux, h feature.HTTP) { Mount(mux, h.Hub, deps) },
	}
}
