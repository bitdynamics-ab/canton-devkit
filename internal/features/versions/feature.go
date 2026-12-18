package versions

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
)

func Feature() feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 10, Summary: "list available Splice versions", New: feature.Static(Command)},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux) },
	}
}
