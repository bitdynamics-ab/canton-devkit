package config

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
)

func Feature() feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 15, Summary: "validate, plan, scaffold and verify LocalNet config files, and print their schema", New: feature.Static(Command)},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux) },
	}
}
