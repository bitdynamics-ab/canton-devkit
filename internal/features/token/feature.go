package token

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 70, Summary: "create, mint, transfer, burn, and check token balances", New: func(feature.CLI) *cobra.Command { return Command(deps) }},
		},
		Screens: []feature.Screen{
			{Name: "tokens", Pages: []string{"/tokens"}, Routes: []string{"/api/tokens"}},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux, deps) },
	}
}
