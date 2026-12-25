package token

import (
	"strings"
	"testing"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func lockValue(expiresAt *time.Time) *lapiv2.Value {
	expiry := &lapiv2.Optional{}
	if expiresAt != nil {
		expiry.Value = &lapiv2.Value{Sum: &lapiv2.Value_Timestamp{Timestamp: expiresAt.UnixMicro()}}
	}
	return &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: &lapiv2.Optional{
		Value: &lapiv2.Value{Sum: &lapiv2.Value_Record{Record: &lapiv2.Record{Fields: []*lapiv2.RecordField{
			{Label: "expiresAt", Value: &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: expiry}}},
		}}}},
	}}}
}

func TestHoldingViewLockedAt(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Minute), now.Add(time.Minute)
	noLock := &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: &lapiv2.Optional{}}}
	for _, tc := range []struct {
		name string
		lock *lapiv2.Value
		want bool
	}{
		{"no lock", noLock, false},
		{"lock without expiry", lockValue(nil), true},
		{"lock expires later", lockValue(&future), true},
		{"lock already expired", lockValue(&past), false},
		{"lock expires now", lockValue(&now), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := v1HoldingView("alice", "admin", "SMK", "10", false)
			for _, f := range view.ViewValue.Fields {
				if f.Label == "lock" {
					f.Value = tc.lock
				}
			}
			v1, ok := extractHoldingViewV1(view)
			if !ok {
				t.Fatal("V1 view not extracted")
			}
			if got := v1.lockedAt(now); got != tc.want {
				t.Errorf("V1 lockedAt = %v, want %v", got, tc.want)
			}
			v2, ok := extractHoldingViewV2(view)
			if !ok {
				t.Fatal("V2 view not extracted")
			}
			if got := v2.lockedAt(now); got != tc.want {
				t.Errorf("V2 lockedAt = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSelectInputHoldings_SkipsLocked(t *testing.T) {
	holdings := []holdingRef{
		{ContractID: "locked", Amount: "10", Locked: true},
		{ContractID: "free", Amount: "60"},
	}
	picked, sum, err := selectInputHoldings(holdings, "1")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(picked) != 1 || picked[0].ContractID != "free" {
		t.Errorf("picked = %+v, want only the unlocked holding", picked)
	}
	if !strings.HasPrefix(sum, "60.") {
		t.Errorf("sum = %q, want 60", sum)
	}
}

func TestSelectInputHoldings_ShortfallNamesLockedAmount(t *testing.T) {
	holdings := []holdingRef{
		{ContractID: "locked", Amount: "10", Locked: true},
		{ContractID: "free", Amount: "60"},
	}
	_, _, err := selectInputHoldings(holdings, "65")
	if err == nil {
		t.Fatal("expected insufficient-funds error")
	}
	for _, want := range []string{"60.0", "10.0", "locked", "65"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestComputeBurn_LeavesLockedHoldings(t *testing.T) {
	picked, change, err := computeBurn([]holdingRef{
		{ContractID: "locked", Amount: "10", Locked: true},
		{ContractID: "free", Amount: "60"},
	}, "5")
	if err != nil {
		t.Fatalf("burn: %v", err)
	}
	if len(picked) != 1 || picked[0].ContractID != "free" || change != "55" {
		t.Errorf("picked = %+v, change = %q; want the unlocked holding and change 55", picked, change)
	}
}
