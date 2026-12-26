package token

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

func TestRunFaucet_RequiresFields(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	err := RunFaucet(context.Background(), nil, FaucetOptions{
		Instance: "demo", Instrument: "RTK", To: "bob",
	})
	if err == nil {
		t.Fatal("want a validation error for missing amount")
	}
}

func TestRunFaucet_DefaultsSourceAndThreadsToTransfer(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	err := RunFaucet(context.Background(), nil, FaucetOptions{
		Instance: "demo", Instrument: "RTK", To: "bob", Amount: "5", Role: "app-user",
	})
	if !errors.Is(err, ErrNeedsV2LocalNet) {
		t.Fatalf("want ErrNeedsV2LocalNet (source defaulted, threaded to transfer), got %v", err)
	}
}

func faucetLedger(views ...*lapiv2.InterfaceView) *fakeLedger {
	var items []*lapiv2.GetActiveContractsResponse
	for _, view := range views {
		items = append(items, &lapiv2.GetActiveContractsResponse{
			ContractEntry: &lapiv2.GetActiveContractsResponse_ActiveContract{ActiveContract: &lapiv2.ActiveContract{
				CreatedEvent: &lapiv2.CreatedEvent{ContractId: "c1", InterfaceViews: []*lapiv2.InterfaceView{view}},
			}},
		})
	}
	return &fakeLedger{
		ResolveActAndReadPartiesFn: func(context.Context) ([]string, error) { return []string{"alice::1220"}, nil },
		ListKnownPartiesFn: func(context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return &adminv2.ListKnownPartiesResponse{PartyDetails: []*adminv2.PartyDetails{{Party: "alice::1220", IsLocal: true}}}, nil
		},
		ActiveContractsFn: func(context.Context, ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			return newStream(items, nil), nil
		},
	}
}

func seedWalletPort(t *testing.T, instance string) {
	t.Helper()
	seedInstance(t, instance)
	state, err := registry.Read(instance)
	if err != nil {
		t.Fatal(err)
	}
	p, err := participants.Resolve(state, "app-provider")
	if err != nil {
		t.Fatal(err)
	}
	state.Ports = map[string]int{p.UIPortKey: 23456}
	if err := registry.Write(state); err != nil {
		t.Fatal(err)
	}
}

func TestRunFaucet_WithoutHolderSaysHowToFund(t *testing.T) {
	for _, tc := range []struct {
		instrument string
		want       []string
	}{
		{"Amulet", []string{"holds Amulet yet", "Tap some", "http://wallet.app-provider.demo.localhost:23456"}},
		{"RTK", []string{"holds RTK yet", "localnet token mint"}},
	} {
		t.Run(tc.instrument, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			seedWalletPort(t, "demo")
			withFakeDial(t, faucetLedger())
			err := RunFaucet(context.Background(), nil, FaucetOptions{
				Instance: "demo", Instrument: tc.instrument, To: "bob", Amount: "5", Endpoint: "fake:0",
			})
			if !errors.Is(err, ErrNoFaucetSource) {
				t.Fatalf("err = %v, want ErrNoFaucetSource", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
		})
	}
}

func TestDefaultFaucetSource_PicksTheHolder(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	withFakeDial(t, faucetLedger(v1HoldingView("alice::1220", "dso::1220", "Amulet", "20", false)))
	got, err := defaultFaucetSource(context.Background(), FaucetOptions{
		Instance: "demo", Instrument: "Amulet", Endpoint: "fake:0",
	})
	if err != nil || got != "alice::1220" {
		t.Errorf("source = %q, %v; want the holder", got, err)
	}
}

func TestMapTokenError_NoFaucetSource(t *testing.T) {
	rec := httptest.NewRecorder()
	mapTokenError(rec, noFaucetSourceError(FaucetOptions{Instrument: "Amulet"}, registry.TokenRef{InstrumentID: "Amulet"}), "faucet")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", rec.Code)
	}
	for _, want := range []string{"NO_FAUCET_SOURCE", "Tap some"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body %q does not mention %q", rec.Body, want)
		}
	}
}
