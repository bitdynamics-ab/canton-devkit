package ledger

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
)

func Feature() feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Developing, Rank: 40, Summary: "query active contracts from a participant endpoint", New: feature.Static(ContractsCommand)},
			{Section: feature.Developing, Rank: 50, Summary: "inspect transactions from a participant endpoint", New: feature.Static(TxCommand)},
		},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) { Mount(mux) },
	}
}
