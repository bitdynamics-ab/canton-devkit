package token

import (
	"encoding/base64"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func buildTransferRecord(t registry.TransferArgs, gen Generation) *lapiv2.Value {
	var sender, receiver *lapiv2.Value
	if gen == genV1 {
		sender = partyValue(accountParty(t.Sender))
		receiver = partyValue(accountParty(t.Receiver))
	} else {
		sender = buildAccountRecord(t.Sender)
		receiver = buildAccountRecord(t.Receiver)
	}
	return recordValue([]field{
		{"sender", sender},
		{"receiver", receiver},
		{"amount", numericValue(t.Amount)},
		{"instrumentId", buildInstrumentIDRecord(t.InstrumentID)},
		{"requestedAt", timestampValue(t.RequestedAt)},
		{"executeBefore", timestampValue(t.ExecuteBefore)},
		{"inputHoldingCids", listValue(t.InputHoldingCids, contractIDValue)},
		{"meta", buildMetadataRecord(t.Meta)},
	})
}

func accountParty(a registry.Account) string {
	if a.Owner != nil {
		return *a.Owner
	}
	return ""
}

func buildAccountRecord(a registry.Account) *lapiv2.Value {
	return recordValue([]field{
		{"owner", optionalPartyValue(a.Owner)},
		{"provider", optionalPartyValue(a.Provider)},
		{"id", textValue(a.ID)},
	})
}

func optionalPartyValue(p *string) *lapiv2.Value {
	if p == nil {
		return &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: &lapiv2.Optional{}}}
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: &lapiv2.Optional{Value: partyValue(*p)}}}
}

func buildInstrumentIDRecord(i registry.InstrumentID) *lapiv2.Value {
	return recordValue([]field{
		{"admin", partyValue(i.Admin)},
		{"id", textValue(i.ID)},
	})
}

func buildMetadataRecord(m registry.Metadata) *lapiv2.Value {
	return recordValue([]field{
		{"values", textMapValue(m.Values)},
	})
}

func buildExtraArgsRecord(ctxData map[string]any, meta registry.Metadata) (*lapiv2.Value, error) {
	cctx, err := buildChoiceContextRecord(ctxData)
	if err != nil {
		return nil, fmt.Errorf("buildExtraArgsRecord.context: %w", err)
	}
	return recordValue([]field{
		{"context", cctx},
		{"meta", buildMetadataRecord(meta)},
	}), nil
}

func choiceContextValues(ctxData map[string]any) map[string]any {
	if inner, ok := ctxData["values"].(map[string]any); ok {
		return inner
	}
	return ctxData
}

func buildChoiceContextRecord(data map[string]any) (*lapiv2.Value, error) {
	values, err := anyValueTextMap(choiceContextValues(data))
	if err != nil {
		return nil, err
	}
	return recordValue([]field{{"values", values}}), nil
}

func anyValueTextMap(data map[string]any) (*lapiv2.Value, error) {
	entries := make([]*lapiv2.TextMap_Entry, 0, len(data))
	for _, k := range sortedKeys(data) {
		anyVal, err := jsonToAnyValue(data[k])
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", k, err)
		}
		entries = append(entries, &lapiv2.TextMap_Entry{Key: k, Value: anyVal})
	}
	return &lapiv2.Value{
		Sum: &lapiv2.Value_TextMap{TextMap: &lapiv2.TextMap{Entries: entries}},
	}, nil
}

func jsonToAnyValue(v any) (*lapiv2.Value, error) {
	switch x := v.(type) {
	case map[string]any:
		if tag, ok := x["tag"].(string); ok && strings.HasPrefix(tag, "AV_") {
			innerVal, err := scalarToAnyValueInner(tag, x["value"])
			if err != nil {
				return nil, err
			}
			return variantValue(tag, innerVal), nil
		}
		if len(x) == 1 {
			for ctor, inner := range x {
				if strings.HasPrefix(ctor, "AV_") {
					innerVal, err := scalarToAnyValueInner(ctor, inner)
					if err != nil {
						return nil, err
					}
					return variantValue(ctor, innerVal), nil
				}
			}
		}
		inner, err := anyValueTextMap(x)
		if err != nil {
			return nil, err
		}
		return variantValue("AV_Map", inner), nil
	case []any:
		items := make([]*lapiv2.Value, 0, len(x))
		for _, it := range x {
			innerVal, err := jsonToAnyValue(it)
			if err != nil {
				return nil, err
			}
			items = append(items, innerVal)
		}
		return variantValue("AV_List", &lapiv2.Value{
			Sum: &lapiv2.Value_List{List: &lapiv2.List{Elements: items}},
		}), nil
	case string:
		return variantValue("AV_Text", textValue(x)), nil
	case float64:
		if x == float64(int64(x)) {
			return variantValue("AV_Int", &lapiv2.Value{
				Sum: &lapiv2.Value_Int64{Int64: int64(x)},
			}), nil
		}
		return variantValue("AV_Decimal",
			numericValue(new(big.Rat).SetFloat64(x).FloatString(18))), nil
	case bool:
		return variantValue("AV_Bool", &lapiv2.Value{Sum: &lapiv2.Value_Bool{Bool: x}}), nil
	case nil:
		return variantValue("AV_Text", textValue("")), nil
	default:
		return nil, fmt.Errorf("unsupported choice-context value type %T", v)
	}
}

func scalarToAnyValueInner(ctor string, inner any) (*lapiv2.Value, error) {
	switch ctor {
	case "AV_Text", "AV_Party", "AV_ContractId", "AV_Reference":
		s, ok := inner.(string)
		if !ok {
			return nil, fmt.Errorf("%s expected string inner, got %T", ctor, inner)
		}
		switch ctor {
		case "AV_Party":
			return partyValue(s), nil
		case "AV_ContractId":
			return contractIDValue(s), nil
		default:
			return textValue(s), nil
		}
	case "AV_Int":
		switch n := inner.(type) {
		case float64:
			return &lapiv2.Value{Sum: &lapiv2.Value_Int64{Int64: int64(n)}}, nil
		case string:
			var iv int64
			if _, err := fmt.Sscan(n, &iv); err != nil {
				return nil, fmt.Errorf("AV_Int parse %q: %w", n, err)
			}
			return &lapiv2.Value{Sum: &lapiv2.Value_Int64{Int64: iv}}, nil
		default:
			return nil, fmt.Errorf("AV_Int expected number, got %T", inner)
		}
	case "AV_Decimal":
		s, ok := inner.(string)
		if !ok {
			s = fmt.Sprintf("%v", inner)
		}
		return numericValue(s), nil
	case "AV_Bool":
		b, ok := inner.(bool)
		if !ok {
			return nil, fmt.Errorf("AV_Bool expected bool, got %T", inner)
		}
		return &lapiv2.Value{Sum: &lapiv2.Value_Bool{Bool: b}}, nil
	case "AV_Date":
		s, ok := inner.(string)
		if !ok {
			return nil, fmt.Errorf("AV_Date expected string, got %T", inner)
		}
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return nil, fmt.Errorf("AV_Date parse %q: %w", s, err)
		}
		days := int32(t.Sub(time.Unix(0, 0)) / (24 * time.Hour))
		return &lapiv2.Value{Sum: &lapiv2.Value_Date{Date: days}}, nil
	case "AV_Time":
		s, ok := inner.(string)
		if !ok {
			return nil, fmt.Errorf("AV_Time expected string, got %T", inner)
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return nil, fmt.Errorf("AV_Time parse %q: %w", s, err)
		}
		return timestampValue(t), nil
	default:
		return jsonToAnyValue(inner)
	}
}

func buildTestTokenExtraArgs(tokenRulesCID string, accountConfigCIDs []string) *lapiv2.Value {
	return recordValue([]field{
		{"context", buildTestTokenChoiceContext(tokenRulesCID, accountConfigCIDs)},
		{"meta", buildMetadataRecord(registry.Metadata{Values: map[string]string{}})},
	})
}

func buildTestTokenChoiceContext(tokenRulesCID string, accountConfigCIDs []string) *lapiv2.Value {
	configElems := make([]*lapiv2.Value, len(accountConfigCIDs))
	for i, cid := range accountConfigCIDs {
		configElems[i] = variantValue("AV_ContractId", contractIDValue(cid))
	}
	values := &lapiv2.Value{Sum: &lapiv2.Value_TextMap{TextMap: &lapiv2.TextMap{
		Entries: []*lapiv2.TextMap_Entry{
			{
				Key: accountConfigsContextKey,
				Value: variantValue("AV_List", &lapiv2.Value{Sum: &lapiv2.Value_List{
					List: &lapiv2.List{Elements: configElems},
				}}),
			},
			{
				Key:   tokenRulesContextKey,
				Value: variantValue("AV_ContractId", contractIDValue(tokenRulesCID)),
			},
		},
	}}}
	return recordValue([]field{{"values", values}})
}

type field struct {
	label string
	value *lapiv2.Value
}

func recordValue(fields []field) *lapiv2.Value {
	rf := make([]*lapiv2.RecordField, len(fields))
	for i, f := range fields {
		rf[i] = &lapiv2.RecordField{Label: f.label, Value: f.value}
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_Record{Record: &lapiv2.Record{Fields: rf}}}
}

func partyValue(p string) *lapiv2.Value {
	return &lapiv2.Value{Sum: &lapiv2.Value_Party{Party: p}}
}

func textValue(s string) *lapiv2.Value {
	return &lapiv2.Value{Sum: &lapiv2.Value_Text{Text: s}}
}

func numericValue(s string) *lapiv2.Value {
	return &lapiv2.Value{Sum: &lapiv2.Value_Numeric{Numeric: s}}
}

func contractIDValue(c string) *lapiv2.Value {
	return &lapiv2.Value{Sum: &lapiv2.Value_ContractId{ContractId: c}}
}

func timestampValue(t time.Time) *lapiv2.Value {
	micros := t.UnixMicro()
	return &lapiv2.Value{Sum: &lapiv2.Value_Timestamp{Timestamp: micros}}
}

func listValue[T any](items []T, fn func(T) *lapiv2.Value) *lapiv2.Value {
	elems := make([]*lapiv2.Value, len(items))
	for i, it := range items {
		elems[i] = fn(it)
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_List{List: &lapiv2.List{Elements: elems}}}
}

func textMapValue(m map[string]string) *lapiv2.Value {
	entries := make([]*lapiv2.TextMap_Entry, 0, len(m))
	for _, k := range sortedKeys(m) {
		entries = append(entries, &lapiv2.TextMap_Entry{Key: k, Value: textValue(m[k])})
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_TextMap{TextMap: &lapiv2.TextMap{Entries: entries}}}
}

type genMapEntry struct {
	key   *lapiv2.Value
	value *lapiv2.Value
}

func genMapValue(entries []genMapEntry) *lapiv2.Value {
	out := make([]*lapiv2.GenMap_Entry, len(entries))
	for i, e := range entries {
		out[i] = &lapiv2.GenMap_Entry{Key: e.key, Value: e.value}
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_GenMap{GenMap: &lapiv2.GenMap{Entries: out}}}
}

func variantValue(constructor string, inner *lapiv2.Value) *lapiv2.Value {
	return &lapiv2.Value{Sum: &lapiv2.Value_Variant{Variant: &lapiv2.Variant{
		Constructor: constructor,
		Value:       inner,
	}}}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func disclosedContractsToProto(in []registry.DisclosedContract) ([]*lapiv2.DisclosedContract, error) {
	out := make([]*lapiv2.DisclosedContract, len(in))
	for i, d := range in {
		blob, err := base64.StdEncoding.DecodeString(d.CreatedEventBlob)
		if err != nil {
			return nil, fmt.Errorf("disclosed[%d] %s: decode createdEventBlob: %w", i, d.ContractID, err)
		}
		out[i] = &lapiv2.DisclosedContract{
			ContractId:       d.ContractID,
			CreatedEventBlob: blob,
			SynchronizerId:   d.SynchronizerID,
		}
	}
	return out, nil
}
