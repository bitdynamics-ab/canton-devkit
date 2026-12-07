package token

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

// TestRunBalance_DerivesFromRegistry covers the only action that's
// fully functional today: balance reads state.Tokens and returns
// pseudo-balances (full InitialSupply to the issuer, 0 to others).
// This pins the contract until the live ACS-derived balance lands.
func TestRunBalance_DerivesFromRegistry(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, happyOpts("demo")); err != nil {
		t.Fatalf("create: %v", err)
	}

	rows, _, err := RunBalance(context.Background(), nil, BalanceOptions{Instance: "demo"})
	if err != nil {
		t.Fatalf("RunBalance: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	r := rows[0]
	if r.InstrumentSymbol != "RTK" || r.Party != "alice::abc" || r.Amount != "1000000" {
		t.Errorf("issuer pseudo-balance drifted: %+v", r)
	}
}

// TestRunBalance_NonIssuerSeesZero — the contract for the
// not-yet-wired phase: non-issuer parties see zero, not the
// InitialSupply. Otherwise the UI's balance card would mislead.
func TestRunBalance_NonIssuerSeesZero(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, happyOpts("demo")); err != nil {
		t.Fatalf("create: %v", err)
	}

	rows, _, err := RunBalance(context.Background(), nil, BalanceOptions{
		Instance: "demo", Party: "bob::xyz",
	})
	if err != nil {
		t.Fatalf("RunBalance: %v", err)
	}
	if len(rows) != 1 || rows[0].Amount != "0" {
		t.Errorf("non-issuer party should see zero; got %+v", rows)
	}
}

// TestRunBalance_FilterByInstrument: --instrument symbol|id filters
// the response. Empty filter returns all instruments.
func TestRunBalance_FilterByInstrument(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, happyOpts("demo")); err != nil {
		t.Fatalf("create RTK: %v", err)
	}
	second := happyOpts("demo")
	second.Symbol = "STK"
	if _, err := RunCreate(nil, second); err != nil {
		t.Fatalf("create STK: %v", err)
	}

	all, _, err := RunBalance(context.Background(), nil, BalanceOptions{Instance: "demo"})
	if err != nil || len(all) != 2 {
		t.Fatalf("expected 2 rows for all instruments, got %d (%v)", len(all), err)
	}

	one, _, err := RunBalance(context.Background(), nil, BalanceOptions{
		Instance: "demo", Instrument: "RTK",
	})
	if err != nil || len(one) != 1 || one[0].InstrumentSymbol != "RTK" {
		t.Errorf("--instrument RTK filter: rows=%+v err=%v", one, err)
	}
}

// TestRunMint_UnsupportedOnInstrument pins the V2-alpha behaviour:
// Amulet (the only seeded instrument) doesn't implement
// BurnMintFactoryV1, and V2 has no generic mint interface, so RunMint
// surfaces ErrUnsupportedOnInstrument. Validation errors (missing
// --to) must still preempt — callers need to distinguish "you forgot
// --to" from "this asset can't be minted".
func TestRunMint_UnsupportedOnInstrument(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, happyOpts("demo")); err != nil {
		t.Fatalf("create: %v", err)
	}

	// Explicit endpoint so the unsupported-instrument path is reached
	// (a missing captured port is ErrUnresolvedLedgerEndpoint instead).
	err := RunMint(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "RTK", To: "bob::xyz", Amount: "100",
		Endpoint: "localhost:1",
	})
	if !errors.Is(err, ErrUnsupportedOnInstrument) {
		t.Errorf("RunMint should surface ErrUnsupportedOnInstrument for assets without standard mint; got %v", err)
	}

	// Missing required field is rejected BEFORE the unsupported error,
	// so callers can distinguish "you forgot --to" from "asset can't mint".
	err = RunMint(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "RTK", Amount: "100",
	})
	if errors.Is(err, ErrUnsupportedOnInstrument) {
		t.Errorf("missing --to should be a validation error, not unsupported-instrument; got %v", err)
	}
}

// TestRunMintLive_SelfMintRejected pins the self-mint guard: minting to
// the issuer's own party (To == IssuerParty) is rejected before any dial
// with a clear, actionable error.
func TestRunMintLive_SelfMintRejected(t *testing.T) {
	ref := registry.TokenRef{
		Symbol: "XYZ", InstrumentID: "XYZ", IssuerParty: "issuer::abc", Status: "on-ledger",
	}
	// To == IssuerParty: guard must fire before any dial.
	err := runMintLive(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "XYZ", To: "issuer::abc", Amount: "100",
		Endpoint: "localhost:1", Role: "app-user",
	}, ref)
	if err == nil {
		t.Fatal("self-mint (To == IssuerParty) must be rejected")
	}
	if !strings.Contains(err.Error(), "self-mint") || !strings.Contains(err.Error(), "distinct party") {
		t.Errorf("self-mint error not actionable: %v", err)
	}
}

// TestRunMintLive_DistinctReceiverPassesGuard confirms the guard does NOT
// short-circuit a distinct-receiver mint: with To != IssuerParty the flow
// proceeds past the guard to the ledger dial (which fails on the bogus
// endpoint), so the error must never be the self-mint guard message.
func TestRunMintLive_DistinctReceiverPassesGuard(t *testing.T) {
	ref := registry.TokenRef{
		Symbol: "XYZ", InstrumentID: "XYZ", IssuerParty: "issuer::abc", Status: "on-ledger",
	}
	err := runMintLive(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "XYZ", To: "bob::xyz", Amount: "100",
		Endpoint: "127.0.0.1:1", Role: "app-user",
	}, ref)
	if err == nil {
		t.Fatal("expected a dial failure against the bogus endpoint")
	}
	if strings.Contains(err.Error(), "self-mint") {
		t.Errorf("distinct-receiver mint must not trip the self-mint guard; got %v", err)
	}
}

// seedOnLedgerToken records an on-ledger instrument in the instance state
// so RunMint/RunBurn take the live path without a real create.
func seedOnLedgerToken(t *testing.T, instance, symbol, issuer string) {
	t.Helper()
	st, err := registry.Read(instance)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if st.Tokens == nil {
		st.Tokens = map[string]registry.TokenRef{}
	}
	st.Tokens[symbol] = registry.TokenRef{
		Symbol: symbol, InstrumentID: symbol, IssuerParty: issuer, Status: "on-ledger",
	}
	if err := registry.Write(st); err != nil {
		t.Fatalf("write state: %v", err)
	}
}

// TestRunMint_AutoResolvesEndpointHitsSelfMintGuard: with a captured
// ledger port and no explicit --endpoint, RunMint auto-discovers the
// endpoint and routes to the live path, so a self-mint (To == issuer)
// surfaces the actionable guard rather than the generic
// ErrUnsupportedOnInstrument. This is the exact gap found in live testing.
func TestRunMint_AutoResolvesEndpointHitsSelfMintGuard(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	setLedgerPort(t, "demo", DefaultRole, 65535)
	seedOnLedgerToken(t, "demo", "XYZ", "issuer::abc")

	err := RunMint(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "XYZ", To: "issuer::abc", Amount: "100",
	})
	if err == nil {
		t.Fatal("self-mint should be rejected")
	}
	if errors.Is(err, ErrUnsupportedOnInstrument) {
		t.Errorf("auto-resolved on-ledger mint must reach the live path, not ErrUnsupportedOnInstrument; got %v", err)
	}
	if !strings.Contains(err.Error(), "self-mint") {
		t.Errorf("expected the self-mint guard message; got %v", err)
	}
}

// TestRunMint_AutoResolvesEndpointDistinctReceiver: with a captured port
// and a distinct receiver, the auto-resolved live path proceeds past the
// guard to a ledger dial (which fails on the unreachable port) — never the
// self-mint message and never ErrUnsupportedOnInstrument.
func TestRunMint_AutoResolvesEndpointDistinctReceiver(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	setLedgerPort(t, "demo", DefaultRole, 1)
	seedOnLedgerToken(t, "demo", "XYZ", "issuer::abc")

	err := RunMint(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "XYZ", To: "bob::xyz", Amount: "100",
	})
	if err == nil {
		t.Fatal("expected a dial failure against the unreachable port")
	}
	if errors.Is(err, ErrUnsupportedOnInstrument) {
		t.Errorf("distinct-receiver mint must reach the live path; got %v", err)
	}
	if strings.Contains(err.Error(), "self-mint") {
		t.Errorf("distinct-receiver mint must not trip the self-mint guard; got %v", err)
	}
}

// TestRunMint_UnresolvedWhenNoLedgerPort: with no captured port,
// auto-resolution yields "" and RunMint returns the actionable
// unresolved-endpoint error (instance, role, restart, --endpoint) —
// never ErrUnsupportedOnInstrument.
func TestRunMint_UnresolvedWhenNoLedgerPort(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	seedOnLedgerToken(t, "demo", "XYZ", "issuer::abc")

	err := RunMint(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "XYZ", To: "bob::xyz", Amount: "100",
	})
	if !errors.Is(err, ErrUnresolvedLedgerEndpoint) {
		t.Errorf("no captured port should surface ErrUnresolvedLedgerEndpoint; got %v", err)
	}
	if errors.Is(err, ErrUnsupportedOnInstrument) {
		t.Errorf("missing port must not be mislabeled as unsupported instrument")
	}
	msg := err.Error()
	for _, want := range []string{"demo", DefaultRole, "restart", "--endpoint"} {
		if !strings.Contains(msg, want) {
			t.Errorf("unresolved error missing %q: %v", want, err)
		}
	}
}

// TestRunTransfer_UnknownSymbol: with no endpoint, RunTransfer falls back
// to ErrNeedsV2LocalNet after field-validation, even for an unknown symbol
// (the user then adds --endpoint, where unknown symbols are raw ids).
func TestRunTransfer_UnknownSymbol(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	err := RunTransfer(context.Background(), nil, TransferOptions{
		Instance: "demo", Instrument: "GHOST", From: "a", To: "b", Amount: "1",
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrNeedsV2LocalNet) {
		t.Errorf("no-endpoint transfer should surface ErrNeedsV2LocalNet; got %v", err)
	}
}

// TestRunTransfer_AutoResolvesEndpoint: with a captured ledger port and no
// explicit --endpoint, RunTransfer auto-discovers the endpoint and attempts
// the live path instead of returning ErrNeedsV2LocalNet.
func TestRunTransfer_AutoResolvesEndpoint(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	setLedgerPort(t, "demo", DefaultRole, 1)
	seedOnLedgerToken(t, "demo", "XYZ", "issuer::abc")

	err := RunTransfer(context.Background(), nil, TransferOptions{
		Instance: "demo", Instrument: "XYZ", From: "a::1", To: "b::2", Amount: "1",
	})
	if err == nil {
		t.Fatal("expected a live-path error against the unreachable port")
	}
	if errors.Is(err, ErrNeedsV2LocalNet) {
		t.Errorf("captured port should drive the live path, not ErrNeedsV2LocalNet; got %v", err)
	}
}

// --- holdings provenance (live ACS vs registry fallback) -----------

// setLedgerPort records a participant_ledger_<role> port on an
// already-seeded instance so ResolveLedgerEndpoint / BalanceSource see
// a live endpoint without a real participant.
func setLedgerPort(t *testing.T, instance, role string, port int) {
	t.Helper()
	st, err := registry.Read(instance)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	st.Ports["participant_ledger_"+role] = port
	if err := registry.Write(st); err != nil {
		t.Fatalf("write state: %v", err)
	}
}

// TestRunBalance_RegistryFallbackTaggedRegistry: with no captured
// ledger port (instance down / pre-port-capture), RunBalance takes the
// pseudo-balance path and every row is tagged SourceRegistry so the
// surfaces can flag it as not-on-ledger.
func TestRunBalance_RegistryFallbackTaggedRegistry(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, happyOpts("demo")); err != nil {
		t.Fatalf("create: %v", err)
	}
	rows, _, err := RunBalance(context.Background(), nil, BalanceOptions{Instance: "demo"})
	if err != nil {
		t.Fatalf("RunBalance: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].Source != SourceRegistry {
		t.Errorf("registry-fallback row Source = %q, want %q", rows[0].Source, SourceRegistry)
	}
}

// TestBalanceSource pins the pure source-selection contract both
// surfaces rely on to set the response-level provenance + banner.
func TestBalanceSource(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	// No port, no explicit endpoint → registry.
	if got := BalanceSource(BalanceOptions{Instance: "demo", Role: "app-user"}); got != SourceRegistry {
		t.Errorf("no-port BalanceSource = %q, want %q", got, SourceRegistry)
	}
	// Explicit endpoint always wins → ledger.
	if got := BalanceSource(BalanceOptions{Instance: "demo", Endpoint: "fake:0"}); got != SourceLedger {
		t.Errorf("explicit-endpoint BalanceSource = %q, want %q", got, SourceLedger)
	}
	// Captured port → ledger (auto-discovery), even with no explicit endpoint.
	setLedgerPort(t, "demo", "app-user", 2901)
	if got := BalanceSource(BalanceOptions{Instance: "demo", Role: "app-user"}); got != SourceLedger {
		t.Errorf("captured-port BalanceSource = %q, want %q", got, SourceLedger)
	}
}

// TestRunBalanceLive_TagsRowsLedger: when the live ACS yields a holding,
// the summed row is tagged SourceLedger. Uses the fakeLedger seam and one
// HoldingViewV2-shaped event to exercise the real row-construction path.
func TestRunBalanceLive_TagsRowsLedger(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	fake := &fakeLedger{
		ListKnownPartiesFn: func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return &adminv2.ListKnownPartiesResponse{
				PartyDetails: []*adminv2.PartyDetails{{Party: "app_user_alice", IsLocal: true}},
			}, nil
		},
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			return newStream([]*lapiv2.GetActiveContractsResponse{
				holdingContract("app_user_alice", "USD", "issuer::adm", "42.0"),
			}, nil), nil
		},
	}
	withFakeDial(t, fake)

	rows, _, err := runBalanceLive(context.Background(), liveOpts("demo", "app-user"))
	if err != nil {
		t.Fatalf("runBalanceLive: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].Amount != "42.0" || rows[0].Party != "app_user_alice" {
		t.Errorf("row drifted: %+v", rows[0])
	}
	if rows[0].Source != SourceLedger {
		t.Errorf("live row Source = %q, want %q", rows[0].Source, SourceLedger)
	}
}

// holdingContract builds a GetActiveContractsResponse carrying one
// HoldingViewV2-shaped InterfaceView. Reuses the production value builders
// so the test view matches what the real participant emits.
func holdingContract(owner, instrumentID, admin, amount string) *lapiv2.GetActiveContractsResponse {
	view := recordValue([]field{
		{"account", recordValue([]field{
			{"owner", optionalPartyValue(&owner)},
		})},
		{"instrumentId", recordValue([]field{
			{"admin", partyValue(admin)},
			{"id", textValue(instrumentID)},
		})},
		{"amount", numericValue(amount)},
	})
	return &lapiv2.GetActiveContractsResponse{
		ContractEntry: &lapiv2.GetActiveContractsResponse_ActiveContract{
			ActiveContract: &lapiv2.ActiveContract{
				CreatedEvent: &lapiv2.CreatedEvent{
					InterfaceViews: []*lapiv2.InterfaceView{{ViewValue: view.GetRecord()}},
				},
			},
		},
	}
}

// TestTrimDecimal keeps supply figures readable in the cap error — an
// operator who typed 2001 should see 2001, not 2001.0000000000.
func TestTrimDecimal(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"2001", "2001"},
		{"2001.0000000000", "2001"},
		{"1.5", "1.5"},
		{"0", "0"},
	} {
		r, ok := new(big.Rat).SetString(tc.in)
		if !ok {
			t.Fatalf("bad fixture %q", tc.in)
		}
		if got := trimDecimal(r); got != tc.want {
			t.Errorf("trimDecimal(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestEnforceSupplyCap_NoDeclaredSupplyIsUncapped proves instruments with
// no recorded initial supply (Amulet, anything not created here) are never
// blocked — the cap is opt-in via `token create`.
func TestEnforceSupplyCap_NoDeclaredSupply(t *testing.T) {
	err := enforceSupplyCap(context.Background(),
		MintOptions{Instance: "nope", Amount: "1"},
		registry.TokenRef{Symbol: "AMT", InstrumentID: "Amulet", InitialSupply: ""})
	if err != nil {
		t.Errorf("uncapped instrument should mint freely, got %v", err)
	}
}
