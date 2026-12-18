//go:build integration

package canton

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func localnetParticipantEndpoint() string {
	if v := os.Getenv("CANTON_DEVKIT_TEST_LEDGER_ENDPOINT"); v != "" {
		return v
	}
	return "localhost:5001"
}

func localnetScanBaseURL() string {
	if v := os.Getenv("CANTON_DEVKIT_TEST_SCAN_URL"); v != "" {
		return v
	}
	return "http://scan.dev.localhost:4000"
}

func devLocalNetTokenSource(t *testing.T, participant string) ledger.TokenSource {
	t.Helper()

	return ledger.TokenSourceFunc(func(context.Context) (string, error) {
		in := splice.CredentialInputs{
			Participant: participant,
			User:        "ledger-api-user",
			Audience:    "https://canton.network.global",
		}
		return splice.SignToken(in)
	})
}

func TestIntegration_LedgerEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  localnetParticipantEndpoint(),
		Token:     devLocalNetTokenSource(t, "app-user"),
		PlainText: true,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = c.Close() }()

	end, err := c.LedgerEnd(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") ||
			strings.Contains(err.Error(), "Unavailable") {
			t.Skipf("LocalNet not reachable at %s — run `localnet up dev` first: %v",
				localnetParticipantEndpoint(), err)
		}
		t.Fatalf("LedgerEnd: %v", err)
	}
	if end.Offset < 0 {
		t.Errorf("Offset = %d, want >= 0", end.Offset)
	}
}

func TestIntegration_ListKnownParties(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  localnetParticipantEndpoint(),
		Token:     devLocalNetTokenSource(t, "app-user"),
		PlainText: true,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = c.Close() }()

	resp, err := c.ListKnownParties(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") {
			t.Skipf("LocalNet not reachable; run `localnet up dev`: %v", err)
		}
		t.Fatalf("ListKnownParties: %v", err)
	}
	if len(resp.GetPartyDetails()) == 0 {
		t.Errorf("expected at least 1 party on a real LocalNet, got 0 — auth or init regression")
	}
}

func TestIntegration_ScanDsoInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, err := registry.Dial(registry.DialOptions{
		BaseURL: localnetScanBaseURL(),
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	dso, err := c.GetDsoInfo(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") {
			t.Skipf("Splice scan app not reachable at %s — run `localnet up dev`: %v",
				localnetScanBaseURL(), err)
		}
		t.Fatalf("GetDsoInfo: %v", err)
	}
	if dso.DsoParty == "" {
		t.Errorf("DsoParty is empty — scan app responded but DSO not initialised?")
	}
	if !strings.HasPrefix(dso.DsoParty, "DSO::") {
		t.Errorf("DsoParty = %q, want prefix DSO:: — Splice convention changed?", dso.DsoParty)
	}
}
