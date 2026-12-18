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

func TestRunBalance_DerivesFromRegistry(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, registryDeps(), happyOpts("demo")); err != nil {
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

func TestRunBalance_NonIssuerSeesZero(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, registryDeps(), happyOpts("demo")); err != nil {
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

func TestRunBalance_FilterByInstrument(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, registryDeps(), happyOpts("demo")); err != nil {
		t.Fatalf("create RTK: %v", err)
	}
	second := happyOpts("demo")
	second.Symbol = "STK"
	if _, err := RunCreate(nil, registryDeps(), second); err != nil {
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

func TestRunMint_UnsupportedOnInstrument(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, registryDeps(), happyOpts("demo")); err != nil {
		t.Fatalf("create: %v", err)
	}

	err := RunMint(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "RTK", To: "bob::xyz", Amount: "100",
		Endpoint: "localhost:1",
	})
	if !errors.Is(err, ErrUnsupportedOnInstrument) {
		t.Errorf("RunMint should surface ErrUnsupportedOnInstrument for assets without standard mint; got %v", err)
	}

	err = RunMint(context.Background(), nil, MintOptions{
		Instance: "demo", Instrument: "RTK", Amount: "100",
	})
	if errors.Is(err, ErrUnsupportedOnInstrument) {
		t.Errorf("missing --to should be a validation error, not unsupported-instrument; got %v", err)
	}
}

func TestRunMintLive_SelfMintRejected(t *testing.T) {
	ref := registry.TokenRef{
		Symbol: "XYZ", InstrumentID: "XYZ", IssuerParty: "issuer::abc", Status: "on-ledger",
	}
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

func TestRunBalance_RegistryFallbackTaggedRegistry(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	if _, err := RunCreate(nil, registryDeps(), happyOpts("demo")); err != nil {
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

func TestBalanceSource(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	if got := BalanceSource(BalanceOptions{Instance: "demo", Role: "app-user"}); got != SourceRegistry {
		t.Errorf("no-port BalanceSource = %q, want %q", got, SourceRegistry)
	}
	if got := BalanceSource(BalanceOptions{Instance: "demo", Endpoint: "fake:0"}); got != SourceLedger {
		t.Errorf("explicit-endpoint BalanceSource = %q, want %q", got, SourceLedger)
	}
	setLedgerPort(t, "demo", "app-user", 2901)
	if got := BalanceSource(BalanceOptions{Instance: "demo", Role: "app-user"}); got != SourceLedger {
		t.Errorf("captured-port BalanceSource = %q, want %q", got, SourceLedger)
	}
}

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

func TestEnforceSupplyCap_NoDeclaredSupply(t *testing.T) {
	err := enforceSupplyCap(context.Background(),
		MintOptions{Instance: "nope", Amount: "1"},
		registry.TokenRef{Symbol: "AMT", InstrumentID: "Amulet", InitialSupply: ""})
	if err != nil {
		t.Errorf("uncapped instrument should mint freely, got %v", err)
	}
}
