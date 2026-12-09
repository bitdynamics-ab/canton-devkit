package token

import (
	"strconv"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func TestBuildActivity_Mint(t *testing.T) {
	txs := []rawTx{{
		offset: 10, updateID: "u10", recordTime: "t10",
		deltas: []rawHoldingDelta{
			{party: "bob", instrument: "MYT", amount: "1000.0", created: true},
		},
	}}
	got := activityEvents(txs, "MYT", -1, 50)
	if len(got) != 1 {
		t.Fatalf("want 1 event, got %d", len(got))
	}
	ev := got[0]
	if ev.Kind != "mint" || ev.Amount != "1000" {
		t.Errorf("kind/amount: got %s/%s, want mint/1000", ev.Kind, ev.Amount)
	}
	if len(ev.Senders) != 0 || len(ev.Receivers) != 1 || ev.Receivers[0].Party != "bob" {
		t.Errorf("receivers wrong: %+v", ev)
	}
}

func TestBuildActivity_Burn(t *testing.T) {
	txs := []rawTx{{
		offset: 20, updateID: "u20",
		deltas: []rawHoldingDelta{
			{party: "bob", instrument: "MYT", amount: "50.0", created: false},
		},
	}}
	got := activityEvents(txs, "MYT", -1, 50)
	if len(got) != 1 || got[0].Kind != "burn" || got[0].Amount != "50" {
		t.Fatalf("want burn/50, got %+v", got)
	}
	if len(got[0].Senders) != 1 || len(got[0].Receivers) != 0 {
		t.Errorf("burn should have a sender, no receiver: %+v", got[0])
	}
}

func TestBuildActivity_TransferWithChange(t *testing.T) {
	txs := []rawTx{{
		offset: 30, updateID: "u30",
		deltas: []rawHoldingDelta{
			{party: "bob", instrument: "MYT", amount: "12.0", created: false},
			{party: "bob", instrument: "MYT", amount: "13.0", created: false},
			{party: "bob", instrument: "MYT", amount: "250.0", created: false},
			{party: "bob", instrument: "MYT", amount: "175.0", created: true},
			{party: "app-user", instrument: "MYT", amount: "100.0", created: true},
		},
	}}
	got := activityEvents(txs, "MYT", -1, 50)
	if len(got) != 1 {
		t.Fatalf("want 1 event, got %d", len(got))
	}
	ev := got[0]
	if ev.Kind != "transfer" || ev.Amount != "100" {
		t.Errorf("kind/amount: got %s/%s, want transfer/100", ev.Kind, ev.Amount)
	}
	if len(ev.Senders) != 1 || ev.Senders[0].Party != "bob" || ev.Senders[0].Amount != "100" {
		t.Errorf("sender wrong: %+v", ev.Senders)
	}
	if len(ev.Receivers) != 1 || ev.Receivers[0].Party != "app-user" || ev.Receivers[0].Amount != "100" {
		t.Errorf("receiver wrong: %+v", ev.Receivers)
	}
}

func TestBuildActivity_FiltersInstrumentAndNewestFirst(t *testing.T) {
	txs := []rawTx{
		{offset: 1, deltas: []rawHoldingDelta{{party: "a", instrument: "MYT", amount: "1.0", created: true}}},
		{offset: 2, deltas: []rawHoldingDelta{{party: "a", instrument: "Amulet", amount: "5.0", created: true}}},
		{offset: 3, deltas: []rawHoldingDelta{{party: "b", instrument: "MYT", amount: "2.0", created: true}}},
	}
	got := activityEvents(txs, "MYT", -1, 50)
	if len(got) != 2 {
		t.Fatalf("want 2 MYT events (Amulet filtered out), got %d", len(got))
	}
	if got[0].Offset != 3 || got[1].Offset != 1 {
		t.Errorf("not newest-first: %d, %d", got[0].Offset, got[1].Offset)
	}
}

func TestBuildActivity_LimitAndZeroNetSkipped(t *testing.T) {
	txs := []rawTx{
		{offset: 1, deltas: []rawHoldingDelta{{party: "a", instrument: "MYT", amount: "1.0", created: true}}},
		{offset: 2, deltas: []rawHoldingDelta{{party: "a", instrument: "MYT", amount: "2.0", created: true}}},
		{offset: 3, deltas: []rawHoldingDelta{{party: "a", instrument: "MYT", amount: "3.0", created: true}}},
		{offset: 4, deltas: []rawHoldingDelta{
			{party: "a", instrument: "MYT", amount: "9.0", created: false},
			{party: "a", instrument: "MYT", amount: "9.0", created: true},
		}},
	}
	got := activityEvents(txs, "MYT", -1, 2)
	if len(got) != 2 {
		t.Fatalf("limit not applied: got %d", len(got))
	}
	for _, ev := range got {
		if ev.Offset == 4 {
			t.Errorf("zero-net transaction should have been skipped")
		}
	}
}

func TestConsumeActivityStream_TruncatesAtCap(t *testing.T) {
	total := maxActivityScan + 5
	upd := make([]*lapiv2.GetUpdatesResponse, total)
	for i := 0; i < total; i++ {
		upd[i] = holdingCreateUpdate(int64(i+1), "u"+strconv.Itoa(i+1), "bob", "MYT", "1.0")
	}
	txs, truncated, err := consumeActivityStream(newUpdatesStream(upd, nil))
	if err != nil {
		t.Fatalf("consumeActivityStream: %v", err)
	}
	if !truncated {
		t.Fatalf("truncated = false; want true after %d retained txs", total)
	}
	if len(txs) != maxActivityScan {
		t.Fatalf("retained %d txs; want cap %d", len(txs), maxActivityScan)
	}
	if txs[0].offset != 6 {
		t.Errorf("oldest kept = %d; want 6 (offsets 1-5 evicted)", txs[0].offset)
	}
	if txs[len(txs)-1].offset != int64(total) {
		t.Errorf("newest kept = %d; want %d", txs[len(txs)-1].offset, total)
	}
}

func TestConsumeActivityStream_BelowCapNotTruncated(t *testing.T) {
	ch := make(chan ledger.StreamItem[*lapiv2.GetUpdatesResponse], 4)
	for i := 0; i < 3; i++ {
		ch <- ledger.StreamItem[*lapiv2.GetUpdatesResponse]{Value: &lapiv2.GetUpdatesResponse{}}
	}
	close(ch)
	_, truncated, err := consumeActivityStream(ch)
	if err != nil {
		t.Fatalf("consumeActivityStream: %v", err)
	}
	if truncated {
		t.Errorf("truncated = true at 3 items; want false (cap is %d)", maxActivityScan)
	}
}

func TestNetTransaction_ExactDecimalNetting(t *testing.T) {
	tx := rawTx{
		offset: 1, updateID: "u1",
		deltas: []rawHoldingDelta{
			{party: "alice", instrument: "MYT", amount: "0.3", created: true},
			{party: "bob", instrument: "MYT", amount: "0.1", created: false},
			{party: "bob", instrument: "MYT", amount: "0.2", created: false},
		},
	}
	ev, ok := netTransaction(tx, "MYT", 18)
	if !ok {
		t.Fatalf("netTransaction returned ok=false")
	}
	if ev.Amount != "0.3" {
		t.Errorf("Amount = %q; want exactly \"0.3\" (big.Float would give 0.30000000000000004)", ev.Amount)
	}
	if len(ev.Senders) != 1 || ev.Senders[0].Amount != "0.3" {
		t.Errorf("sender amount = %+v; want exactly 0.3", ev.Senders)
	}
	if len(ev.Receivers) != 1 || ev.Receivers[0].Amount != "0.3" {
		t.Errorf("receiver amount = %+v; want exactly 0.3", ev.Receivers)
	}
}

func TestNetTransaction_ZeroNet_DropsEvent(t *testing.T) {
	tx := rawTx{
		offset: 1,
		deltas: []rawHoldingDelta{
			{party: "alice", instrument: "MYT", amount: "0.1", created: true},
			{party: "alice", instrument: "MYT", amount: "0.2", created: true},
			{party: "alice", instrument: "MYT", amount: "0.3", created: false},
		},
	}
	_, ok := netTransaction(tx, "MYT", 18)
	if ok {
		t.Errorf("0.1+0.2-0.3 must net to exact zero (event dropped); big.Float would leave drift")
	}
}

func TestNetTransaction_18DPRoundTrip(t *testing.T) {
	const amt = "1.123456789012345678"
	tx := rawTx{
		offset: 1,
		deltas: []rawHoldingDelta{
			{party: "alice", instrument: "MYT", amount: amt, created: false},
			{party: "bob", instrument: "MYT", amount: amt, created: true},
		},
	}
	ev, ok := netTransaction(tx, "MYT", 18)
	if !ok {
		t.Fatalf("netTransaction returned ok=false")
	}
	if ev.Amount != amt {
		t.Errorf("Amount = %q; want %q (18-dp round-trip)", ev.Amount, amt)
	}
}
