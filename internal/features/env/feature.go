package env

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
)

func Feature() feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Lifecycle, Rank: 130, Summary: "emit .env values for ledger/json/admin/wallet/scan", New: feature.Static(Command)},
			{Section: feature.Lifecycle, Rank: 140, Summary: "show local ledger API credentials", New: feature.Static(CredsCommand)},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux) },
	}
}
