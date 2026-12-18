package token

import (
	"strings"
	"testing"
)

func TestSelectInputHoldings_ExactDecimalSum(t *testing.T) {
	holdings := []holdingRef{
		{ContractID: "c1", Amount: "0.1"},
		{ContractID: "c2", Amount: "0.2"},
	}
	picked, sum, err := selectInputHoldings(holdings, "0.3")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(picked) != 2 {
		t.Fatalf("picked = %d, want 2", len(picked))
	}
	if got := strings.TrimRight(strings.TrimRight(sum, "0"), "."); got != "0.3" {
		t.Errorf("sum = %q, want exactly 0.3 (no binary float drift)", sum)
	}
}

func TestSelectInputHoldings_HighPrecisionRoundTrip(t *testing.T) {
	holdings := []holdingRef{
		{ContractID: "c1", Amount: "1.123456789012345678"},
	}
	_, sum, err := selectInputHoldings(holdings, "1.123456789012345678")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if !strings.HasPrefix(sum, "1.123456789012345678") {
		t.Errorf("sum %q must round-trip the 18-dp input exactly", sum)
	}
}

func TestSelectInputHoldings_InsufficientFunds(t *testing.T) {
	holdings := []holdingRef{{ContractID: "c1", Amount: "1"}}
	_, _, err := selectInputHoldings(holdings, "2")
	if err == nil {
		t.Fatal("expected insufficient-funds error")
	}
}
