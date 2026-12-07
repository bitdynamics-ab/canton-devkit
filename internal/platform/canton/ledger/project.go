package ledger

import (
	"encoding/json"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type EventKind string

const (
	EventCreated   EventKind = "created"
	EventArchived  EventKind = "archived"
	EventExercised EventKind = "exercised"
)

type EventSummary struct {
	Kind       EventKind
	ContractID string
	TemplateID string
	Witnesses  []string

	Signatories []string
	Observers   []string

	Choice        string
	ActingParties []string
	Consuming     bool
}

func ProjectTransactionEvents(tx *lapiv2.Transaction) []EventSummary {
	if tx == nil {
		return nil
	}
	evs := tx.GetEvents()
	out := make([]EventSummary, 0, len(evs))
	for _, e := range evs {
		if c := e.GetCreated(); c != nil {
			out = append(out, EventSummary{
				Kind:        EventCreated,
				ContractID:  c.GetContractId(),
				TemplateID:  identString(c.GetTemplateId()),
				Witnesses:   c.GetWitnessParties(),
				Signatories: c.GetSignatories(),
				Observers:   c.GetObservers(),
			})
			continue
		}
		if a := e.GetArchived(); a != nil {
			out = append(out, EventSummary{
				Kind:       EventArchived,
				ContractID: a.GetContractId(),
				TemplateID: identString(a.GetTemplateId()),
				Witnesses:  a.GetWitnessParties(),
			})
			continue
		}
		if x := e.GetExercised(); x != nil {
			out = append(out, EventSummary{
				Kind:          EventExercised,
				ContractID:    x.GetContractId(),
				TemplateID:    identString(x.GetTemplateId()),
				Witnesses:     x.GetWitnessParties(),
				Choice:        x.GetChoice(),
				ActingParties: x.GetActingParties(),
				Consuming:     x.GetConsuming(),
			})
		}
	}
	return out
}

type ReplayEvent struct {
	Kind          EventKind
	NodeID        int32
	ContractID    string
	TemplateID    string
	Choice        string
	ActingParties []string
	Consuming     bool
	Signatories   []string
	Observers     []string
}

func ProjectReplayEvents(tx *lapiv2.Transaction) []ReplayEvent {
	if tx == nil {
		return nil
	}
	evs := tx.GetEvents()
	out := make([]ReplayEvent, 0, len(evs))
	for _, e := range evs {
		switch {
		case e.GetCreated() != nil:
			ce := e.GetCreated()
			out = append(out, ReplayEvent{
				Kind:        EventCreated,
				NodeID:      ce.GetNodeId(),
				ContractID:  ce.GetContractId(),
				TemplateID:  identString(ce.GetTemplateId()),
				Signatories: ce.GetSignatories(),
				Observers:   ce.GetObservers(),
			})
		case e.GetExercised() != nil:
			xe := e.GetExercised()
			out = append(out, ReplayEvent{
				Kind:          EventExercised,
				NodeID:        xe.GetNodeId(),
				ContractID:    xe.GetContractId(),
				TemplateID:    identString(xe.GetTemplateId()),
				Choice:        xe.GetChoice(),
				ActingParties: xe.GetActingParties(),
				Consuming:     xe.GetConsuming(),
			})
		case e.GetArchived() != nil:
			ae := e.GetArchived()
			out = append(out, ReplayEvent{
				Kind:       EventArchived,
				NodeID:     ae.GetNodeId(),
				ContractID: ae.GetContractId(),
				TemplateID: identString(ae.GetTemplateId()),
			})
		}
	}
	return out
}

func identString(id *lapiv2.Identifier) string {
	if id == nil {
		return ""
	}
	return id.GetPackageId() + ":" + id.GetModuleName() + ":" + id.GetEntityName()
}

func RecordToMap(r *lapiv2.Record) map[string]any {
	if r == nil {
		return nil
	}
	out := make(map[string]any, len(r.Fields))
	for _, f := range r.Fields {
		out[f.GetLabel()] = ValueToAny(f.GetValue())
	}
	return out
}

func ValueToAny(v *lapiv2.Value) any {
	if v == nil {
		return nil
	}
	switch s := v.Sum.(type) {
	case *lapiv2.Value_Bool:
		return s.Bool
	case *lapiv2.Value_Int64:
		return s.Int64
	case *lapiv2.Value_Numeric:
		return s.Numeric
	case *lapiv2.Value_Text:
		return s.Text
	case *lapiv2.Value_Party:
		return s.Party
	case *lapiv2.Value_ContractId:
		return s.ContractId
	case *lapiv2.Value_Date:
		return s.Date
	case *lapiv2.Value_Timestamp:
		return s.Timestamp
	case *lapiv2.Value_Record:
		return RecordToMap(s.Record)
	case *lapiv2.Value_List:
		items := s.List.GetElements()
		out := make([]any, len(items))
		for i, e := range items {
			out[i] = ValueToAny(e)
		}
		return out
	case *lapiv2.Value_Optional:
		opt := s.Optional.GetValue()
		if opt == nil {
			return nil
		}
		return ValueToAny(opt)
	default:
		b, _ := json.Marshal(v.Sum)
		return string(b)
	}
}
