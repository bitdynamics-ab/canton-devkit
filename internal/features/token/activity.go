package token

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

const maxActivityScan = 10_000

type activityWindow[T any] struct {
	buf       []T
	cap       int
	start     int
	len       int
	truncated bool
}

func newActivityWindow[T any](capacity int) *activityWindow[T] {
	if capacity < 1 {
		capacity = 1
	}
	return &activityWindow[T]{buf: make([]T, capacity), cap: capacity}
}

func (w *activityWindow[T]) add(v T) {
	if w.len < w.cap {
		w.buf[(w.start+w.len)%w.cap] = v
		w.len++
		return
	}
	w.buf[w.start] = v
	w.start = (w.start + 1) % w.cap
	w.truncated = true
}

func (w *activityWindow[T]) slice() []T {
	out := make([]T, 0, w.len)
	for i := 0; i < w.len; i++ {
		out = append(out, w.buf[(w.start+i)%w.cap])
	}
	return out
}

type PartyDelta struct {
	Party  string `json:"party"`
	Amount string `json:"amount"`
}

type ActivityEvent struct {
	Offset     int64        `json:"offset"`
	UpdateID   string       `json:"update_id"`
	RecordTime string       `json:"record_time"`
	Instrument string       `json:"instrument_id"`
	Kind       string       `json:"kind"`
	Source     string       `json:"source"`
	Amount     string       `json:"amount"`
	Senders    []PartyDelta `json:"senders,omitempty"`
	Receivers  []PartyDelta `json:"receivers,omitempty"`
}

type ActivityResult struct {
	Events    []ActivityEvent `json:"events"`
	Truncated bool            `json:"truncated,omitempty"`
	Endpoint  string          `json:"endpoint,omitempty"`
	Role      string          `json:"role,omitempty"`
}

type rawHoldingDelta struct {
	party      string
	instrument string
	amount     string
	created    bool
}

type rawTx struct {
	offset     int64
	updateID   string
	recordTime string
	deltas     []rawHoldingDelta
}

func activityEvents(txs []rawTx, instrument string, decimals int, limit int) []ActivityEvent {
	out := make([]ActivityEvent, 0, len(txs))
	for _, tx := range txs {
		ev, ok := netTransaction(tx, instrument, decimals)
		if ok {
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Offset > out[j].Offset })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func netTransaction(tx rawTx, instrument string, decimals int) (ActivityEvent, bool) {
	net := map[string]*big.Rat{}
	order := []string{}
	touched := false
	for _, d := range tx.deltas {
		if d.instrument != instrument {
			continue
		}
		touched = true
		amt, ok := new(big.Rat).SetString(zeroIfEmpty(d.amount))
		if !ok {
			continue
		}
		if _, seen := net[d.party]; !seen {
			net[d.party] = new(big.Rat)
			order = append(order, d.party)
		}
		if d.created {
			net[d.party].Add(net[d.party], amt)
		} else {
			net[d.party].Sub(net[d.party], amt)
		}
	}
	if !touched {
		return ActivityEvent{}, false
	}

	var senders, receivers []PartyDelta
	credited := new(big.Rat)
	debited := new(big.Rat)
	for _, p := range order {
		v := net[p]
		switch v.Sign() {
		case 1:
			receivers = append(receivers, PartyDelta{Party: p, Amount: formatDecimal(v, decimals)})
			credited.Add(credited, v)
		case -1:
			mag := new(big.Rat).Neg(v)
			senders = append(senders, PartyDelta{Party: p, Amount: formatDecimal(mag, decimals)})
			debited.Add(debited, mag)
		}
	}
	if len(senders) == 0 && len(receivers) == 0 {
		return ActivityEvent{}, false
	}

	kind := "transfer"
	amount := credited
	switch {
	case len(senders) == 0:
		kind = "mint"
		amount = credited
	case len(receivers) == 0:
		kind = "burn"
		amount = debited
	}
	return ActivityEvent{
		Offset:     tx.offset,
		UpdateID:   tx.updateID,
		RecordTime: tx.recordTime,
		Instrument: instrument,
		Kind:       kind,
		Source:     string(types.ActivitySourceTransaction),
		Amount:     formatDecimal(amount, decimals),
		Senders:    senders,
		Receivers:  receivers,
	}, true
}

func formatDecimal(r *big.Rat, decimals int) string {
	if decimals < 0 {
		decimals = 18
	}
	s := r.FloatString(decimals)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "" || s == "-" {
		return "0"
	}
	return s
}

func RunActivityResult(ctx context.Context, opts BalanceOptions) (ActivityResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	withResolution := func(res ActivityResult) ActivityResult {
		res.Endpoint = opts.Endpoint
		res.Role = opts.Role
		return res
	}
	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,
	}
	client, cleanup, err := dialLedgerFn(ctx, conn)
	if err != nil {
		return ActivityResult{}, err
	}
	defer cleanup()

	parties, err := resolveReadableParties(ctx, client, opts.Instance, opts.Role)
	if err != nil {
		return ActivityResult{}, err
	}
	if len(parties) == 0 {
		return withResolution(ActivityResult{Events: []ActivityEvent{}}), nil
	}

	surfaces, err := discoverTokenSurfaces(ctx, client)
	if err != nil {
		return ActivityResult{}, err
	}
	if !surfaces.Any() {
		return withResolution(ActivityResult{Events: []ActivityEvent{}}), nil
	}

	if surfaces.HasEventLog {
		res, elErr := RunActivityViaEventLog(ctx, client, parties, opts)
		if elErr != nil && !isEventLogFallbackSafe(ctx, elErr) {
			return ActivityResult{}, elErr
		}
		if elErr == nil && len(res.Events) > 0 {
			return withResolution(res), nil
		}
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
				EventFormat:      holdingInterfaceFilter(surfaces, parties),
				TransactionShape: lapiv2.TransactionShape_TRANSACTION_SHAPE_ACS_DELTA,
			},
		},
	})
	if err != nil {
		return ActivityResult{}, fmt.Errorf("open updates stream: %w", err)
	}

	txs, truncated, err := consumeActivityStream(stream)
	if err != nil {
		return ActivityResult{}, err
	}

	decimals := instrumentDecimals(opts.Instance, opts.Instrument)
	return withResolution(ActivityResult{
		Events:    activityEvents(txs, opts.Instrument, decimals, limit),
		Truncated: truncated,
	}), nil
}

func isEventLogFallbackSafe(ctx context.Context, err error) bool {
	if err == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func consumeActivityStream(stream <-chan ledger.StreamItem[*lapiv2.GetUpdatesResponse]) ([]rawTx, bool, error) {
	byContract := map[string]rawHoldingDelta{}
	win := newActivityWindow[rawTx](maxActivityScan)
	for item := range stream {
		if item.Err != nil {
			return nil, false, fmt.Errorf("updates stream: %w", item.Err)
		}
		t := item.Value.GetTransaction()
		if t == nil {
			continue
		}
		tx := rawTx{offset: t.GetOffset(), updateID: t.GetUpdateId()}
		if t.GetRecordTime() != nil {
			tx.recordTime = t.GetRecordTime().AsTime().Format(time.RFC3339Nano)
		}
		for _, e := range t.GetEvents() {
			if c := e.GetCreated(); c != nil {
				if view, ok := extractBestHoldingView(c.GetInterfaceViews()); ok {
					d := rawHoldingDelta{
						party:      view.Owner,
						instrument: view.InstrumentID,
						amount:     view.Amount,
						created:    true,
					}
					byContract[c.GetContractId()] = d
					tx.deltas = append(tx.deltas, d)
				}
				continue
			}
			if a := e.GetArchived(); a != nil {
				if d, ok := byContract[a.GetContractId()]; ok {
					tx.deltas = append(tx.deltas, rawHoldingDelta{
						party:      d.party,
						instrument: d.instrument,
						amount:     d.amount,
						created:    false,
					})
				}
			}
		}
		if len(tx.deltas) > 0 {
			win.add(tx)
		}
	}
	return win.slice(), win.truncated, nil
}

func instrumentDecimals(instance, instrument string) int {
	state, err := registry.Read(instance)
	if err != nil {
		return -1
	}
	for _, ref := range state.Tokens {
		if ref.InstrumentID == instrument || ref.Symbol == instrument {
			if ref.Decimals > 0 {
				return ref.Decimals
			}
		}
	}
	return -1
}
