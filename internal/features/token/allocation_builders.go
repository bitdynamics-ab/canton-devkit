package token

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func buildSettlementInfoRecord(s registry.SettlementInfo) *lapiv2.Value {
	return recordValue([]field{
		{"executors", listValue(s.Executors, partyValue)},
		{"id", textValue(s.ID)},
		{"cid", optionalValue(nil)},
		{"meta", buildMetadataRecord(s.Meta)},
	})
}

func buildTransferLegSideRecord(s registry.TransferLegSide) *lapiv2.Value {
	return recordValue([]field{
		{"transferLegId", textValue(s.TransferLegID)},
		{"side", enumValue(s.Side)},
		{"otherside", buildAccountRecord(s.Otherside)},
		{"amount", numericValue(s.Amount)},
		{"instrumentId", textValue(s.InstrumentID)},
		{"meta", buildMetadataRecord(s.Meta)},
	})
}

func enumValue(constructor string) *lapiv2.Value {
	return &lapiv2.Value{Sum: &lapiv2.Value_Enum{Enum: &lapiv2.Enum{Constructor: constructor}}}
}

func buildAllocationSpecRecord(a registry.AllocationSpecification) *lapiv2.Value {
	var deadline *lapiv2.Value
	if a.SettlementDeadline != nil {
		deadline = timestampValue(*a.SettlementDeadline)
	}
	var nextFunding *lapiv2.Value
	if a.NextIterationFunding != nil {
		nextFunding = numericTextMapValue(a.NextIterationFunding)
	}
	return recordValue([]field{
		{"admin", partyValue(a.Admin)},
		{"authorizer", buildAccountRecord(a.Authorizer)},
		{"transferLegSides", listValue(a.TransferLegSides, buildTransferLegSideRecord)},
		{"settlementDeadline", optionalValue(deadline)},
		{"nextIterationFunding", optionalValue(nextFunding)},
		{"committed", boolValue(a.Committed)},
		{"meta", buildMetadataRecord(a.Meta)},
	})
}

func optionalValue(inner *lapiv2.Value) *lapiv2.Value {
	if inner == nil {
		return &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: &lapiv2.Optional{}}}
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: &lapiv2.Optional{Value: inner}}}
}

func numericTextMapValue(m map[string]string) *lapiv2.Value {
	entries := make([]*lapiv2.TextMap_Entry, 0, len(m))
	for _, k := range sortedKeys(m) {
		entries = append(entries, &lapiv2.TextMap_Entry{Key: k, Value: numericValue(m[k])})
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_TextMap{TextMap: &lapiv2.TextMap{Entries: entries}}}
}
