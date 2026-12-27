package skills

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
)

func Feature() feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 100, Summary: "browse and install workflow guides for DevKit commands", New: feature.Static(Command)},
		},
		Screens: []feature.Screen{
			{Name: "skills", Pages: []string{"/agent"}, Routes: []string{"/api/skills"}},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux) },
	}
}
