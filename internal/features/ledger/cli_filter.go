package ledger

import (
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
)

func buildEventFormat(parties, templates []string, verbose bool) *lapiv2.EventFormat {
	return ledger.BuildEventFormat(parties, templates, verbose)
}

func buildUpdateFormat(parties, templates []string, verbose bool) *lapiv2.UpdateFormat {
	return ledger.BuildUpdateFormat(parties, templates, verbose,
		lapiv2.TransactionShape_TRANSACTION_SHAPE_ACS_DELTA)
}

func buildTemplateFilters(templates []string) (*lapiv2.Filters, error) {
	return ledger.BuildTemplateFilters(templates)
}
