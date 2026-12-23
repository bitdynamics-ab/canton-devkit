package check

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Lifecycle, Rank: 165, Summary: "test a running instance end to end and name what is broken", New: func(feature.CLI) *cobra.Command { return Command(deps) }},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux, deps) },
	}
}
