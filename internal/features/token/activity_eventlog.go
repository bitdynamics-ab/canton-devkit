package token

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

const eventLogHoldingsChangeChoice = "EventLog_HoldingsChange"

const (
	transferSideSenderCtor   = "SenderSide"
	transferSideReceiverCtor = "ReceiverSide"
	transferSideSender       = "sender"
	transferSideReceiver     = "receiver"
)

func RunActivityViaEventLog(ctx context.Context, client LedgerClient, parties []string, opts BalanceOptions) (ActivityResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}

	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return ActivityResult{}, fmt.Errorf("ledger end: %w", err)
	}
	endInc := end.Offset

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.Updates(streamCtx, ledger.UpdatesRequest{
		BeginExclusive: 0,
		EndInclusive:   &endInc,
		UpdateFormat: &lapiv2.UpdateFormat{
			IncludeTransactions: &lapiv2.TransactionFormat{
				EventFormat:      eventLogInterfaceFilter(parties),
				TransactionShape: lapiv2.TransactionShape_TRANSACTION_SHAPE_LEDGER_EFFECTS,
			},
		},
	})
	if err != nil {
		return ActivityResult{}, fmt.Errorf("open updates stream: %w", err)
	}

	events, truncated, err := consumeEventLogStream(stream, opts.Instrument)
	if err != nil {
		return ActivityResult{}, err
	}

	decimals := instrumentDecimals(opts.Instance, opts.Instrument)
	return ActivityResult{
		Events:    renderEventLogActivity(events, decimals, limit),
		Truncated: truncated,
	}, nil
}

func eventLogInterfaceFilter(parties []string) *lapiv2.EventFormat {
	pkg, mod, entity := splitInterfaceID(EventLogInterfaceV2)
	entry := &lapiv2.CumulativeFilter{
		IdentifierFilter: &lapiv2.CumulativeFilter_InterfaceFilter{
			InterfaceFilter: &lapiv2.InterfaceFilter{
				InterfaceId:          &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				IncludeInterfaceView: false,
			},
		},
	}
	filter := &lapiv2.Filters{Cumulative: []*lapiv2.CumulativeFilter{entry}}
	if len(parties) == 0 {
		return &lapiv2.EventFormat{FiltersForAnyParty: filter, Verbose: true}
	}
	byParty := make(map[string]*lapiv2.Filters, len(parties))
	for _, p := range parties {
		byParty[p] = filter
	}
	return &lapiv2.EventFormat{FiltersByParty: byParty, Verbose: true}
}

func consumeEventLogStream(stream <-chan ledger.StreamItem[*lapiv2.GetUpdatesResponse], instrument string) ([]types.TokenActivityEvent, bool, error) {
	win := newActivityWindow[types.TokenActivityEvent](maxActivityScan)
	seen := map[string]struct{}{}
	for item := range stream {
		if item.Err != nil {
			return nil, false, fmt.Errorf("updates stream: %w", item.Err)
		}
		t := item.Value.GetTransaction()
		if t == nil {
			continue
		}
		for _, e := range t.GetEvents() {
			x := e.GetExercised()
			if x == nil || !isEventLogHoldingsChange(x) {
				continue
			}
			ev, ok := decodeHoldingsChange(x, t, instrument)
			if !ok {
				continue
			}
			key := holdingsChangeDedupKey(ev)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			win.add(ev)
		}
	}
	return win.slice(), win.truncated, nil
}

func isEventLogHoldingsChange(x *lapiv2.ExercisedEvent) bool {
	if x.GetChoice() != eventLogHoldingsChangeChoice {
		return false
	}
	_, mod, entity := splitInterfaceID(EventLogInterfaceV2)
	if id := x.GetInterfaceId(); id != nil {
		return id.GetModuleName() == mod && id.GetEntityName() == entity
	}
	return true
}

func decodeHoldingsChange(x *lapiv2.ExercisedEvent, t *lapiv2.Transaction, instrument string) (types.TokenActivityEvent, bool) {
	rec := recordOf(x.GetChoiceArgument())
	if rec == nil {
		return types.TokenActivityEvent{}, false
	}
	ev := types.TokenActivityEvent{
		Source:       types.ActivitySourceEventLog,
		UpdateID:     t.GetUpdateId(),
		Offset:       t.GetOffset(),
		InstrumentID: instrument,
	}
	if t.GetRecordTime() != nil {
		ev.RecordTime = t.GetRecordTime().AsTime().Format(time.RFC3339Nano)
	}
	for _, f := range rec.Fields {
		switch f.Label {
		case "admin":
			ev.Admin = partyOf(f.Value)
		case "account":
			ev.Account = accountOwner(f.Value)
		case "inputHoldingCids":
			ev.ConsumedHoldingCount = listLen(f.Value)
		case "outputHoldingCids":
			ev.CreatedHoldingCount = listLen(f.Value)
		case "transferLegSides":
			ev.TransferLegs = decodeTransferLegs(f.Value, instrument)
		}
	}
	if len(ev.TransferLegs) == 0 {
		return types.TokenActivityEvent{}, false
	}
	return ev, true
}

func holdingsChangeDedupKey(ev types.TokenActivityEvent) string {
	legIDs := make([]string, 0, len(ev.TransferLegs))
	for _, leg := range ev.TransferLegs {
		legIDs = append(legIDs, leg.TransferLegID)
	}
	sort.Strings(legIDs)
	return ev.UpdateID + "\x00" + strings.Join(legIDs, "\x00")
}

func decodeTransferLegs(v *lapiv2.Value, instrument string) []types.TokenTransferLeg {
	var out []types.TokenTransferLeg
	for _, el := range listElems(v) {
		rec := recordOf(el)
		if rec == nil {
			continue
		}
		var leg types.TokenTransferLeg
		for _, f := range rec.Fields {
			switch f.Label {
			case "transferLegId":
				leg.TransferLegID = textOf(f.Value)
			case "side":
				leg.Side = transferSideLabel(f.Value)
			case "otherside":
				leg.Otherside = accountOwner(f.Value)
			case "amount":
				leg.Amount = numericOf(f.Value)
			case "instrumentId":
				leg.InstrumentID = textOf(f.Value)
			}
		}
		if leg.InstrumentID != instrument {
			continue
		}
		out = append(out, leg)
	}
	return out
}

func renderEventLogActivity(events []types.TokenActivityEvent, decimals, limit int) []ActivityEvent {
	out := make([]ActivityEvent, 0, len(events))
	for _, ev := range events {
		if rendered, ok := renderOneEventLog(ev, decimals); ok {
			out = append(out, rendered)
		}
	}
	sortByOffsetDesc(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func renderOneEventLog(ev types.TokenActivityEvent, decimals int) (ActivityEvent, bool) {
	credit := map[string]*big.Rat{}
	debit := map[string]*big.Rat{}
	var creditOrder, debitOrder []string
	add := func(m map[string]*big.Rat, order *[]string, party string, amt *big.Rat) {
		if party == "" {
			return
		}
		if _, seen := m[party]; !seen {
			m[party] = new(big.Rat)
			*order = append(*order, party)
		}
		m[party].Add(m[party], amt)
	}

	for _, leg := range ev.TransferLegs {
		amt, ok := new(big.Rat).SetString(zeroIfEmpty(leg.Amount))
		if !ok {
			continue
		}
		switch leg.Side {
		case transferSideReceiver:
			add(credit, &creditOrder, ev.Account, amt)
			add(debit, &debitOrder, leg.Otherside, amt)
		case transferSideSender:
			add(debit, &debitOrder, ev.Account, amt)
			add(credit, &creditOrder, leg.Otherside, amt)
		}
	}

	receivers := deltasFrom(credit, creditOrder, decimals)
	senders := deltasFrom(debit, debitOrder, decimals)
	if len(senders) == 0 && len(receivers) == 0 {
		return ActivityEvent{}, false
	}

	kind := "transfer"
	amount := sumRats(credit)
	switch {
	case len(senders) == 0:
		kind = "mint"
		amount = sumRats(credit)
	case len(receivers) == 0:
		kind = "burn"
		amount = sumRats(debit)
	}

	return ActivityEvent{
		Offset:     ev.Offset,
		UpdateID:   ev.UpdateID,
		RecordTime: ev.RecordTime,
		Instrument: ev.InstrumentID,
		Kind:       kind,
		Source:     string(types.ActivitySourceEventLog),
		Amount:     formatDecimal(amount, decimals),
		Senders:    senders,
		Receivers:  receivers,
	}, true
}

func sumRats(m map[string]*big.Rat) *big.Rat {
	total := new(big.Rat)
	for _, v := range m {
		total.Add(total, v)
	}
	return total
}

func deltasFrom(m map[string]*big.Rat, order []string, decimals int) []PartyDelta {
	var out []PartyDelta
	for _, p := range order {
		v := m[p]
		if v.Sign() == 0 {
			continue
		}
		out = append(out, PartyDelta{Party: p, Amount: formatDecimal(v, decimals)})
	}
	return out
}

func sortByOffsetDesc(evs []ActivityEvent) {
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].Offset > evs[j].Offset })
}

func accountOwner(v *lapiv2.Value) string {
	rec := recordOf(v)
	if rec == nil {
		return ""
	}
	for _, f := range rec.Fields {
		if f.Label == "owner" {
			return optionalPartyOf(f.Value)
		}
	}
	return ""
}

func transferSideLabel(v *lapiv2.Value) string {
	if v == nil {
		return ""
	}
	e, ok := v.Sum.(*lapiv2.Value_Enum)
	if !ok || e.Enum == nil {
		return ""
	}
	switch e.Enum.GetConstructor() {
	case transferSideSenderCtor:
		return transferSideSender
	case transferSideReceiverCtor:
		return transferSideReceiver
	}
	return ""
}

func listElems(v *lapiv2.Value) []*lapiv2.Value {
	if v == nil {
		return nil
	}
	if l, ok := v.Sum.(*lapiv2.Value_List); ok && l.List != nil {
		return l.List.GetElements()
	}
	return nil
}

func listLen(v *lapiv2.Value) int { return len(listElems(v)) }
