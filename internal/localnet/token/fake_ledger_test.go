package token

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

type fakeLedger struct {
	LedgerEndFn                func(ctx context.Context) (ledger.LedgerEnd, error)
	ActiveContractsFn          func(ctx context.Context, req ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error)
	UpdatesFn                  func(ctx context.Context, req ledger.UpdatesRequest) (<-chan ledger.StreamItem[*lapiv2.GetUpdatesResponse], error)
	ResolveActAndReadPartiesFn func(ctx context.Context) ([]string, error)
	ListKnownPartiesFn         func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error)
	GrantUserActAndReadAsFn    func(ctx context.Context, userID string, parties []string) error
	ListKnownPackagesFn        func(ctx context.Context) (*adminv2.ListKnownPackagesResponse, error)
}

func (f *fakeLedger) LedgerEnd(ctx context.Context) (ledger.LedgerEnd, error) {
	if f.LedgerEndFn != nil {
		return f.LedgerEndFn(ctx)
	}
	return ledger.LedgerEnd{Offset: 1}, nil
}

func (f *fakeLedger) ActiveContracts(ctx context.Context, req ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
	if f.ActiveContractsFn != nil {
		return f.ActiveContractsFn(ctx, req)
	}
	return newStream(nil, nil), nil
}

func (f *fakeLedger) Updates(ctx context.Context, req ledger.UpdatesRequest) (<-chan ledger.StreamItem[*lapiv2.GetUpdatesResponse], error) {
	if f.UpdatesFn != nil {
		return f.UpdatesFn(ctx, req)
	}
	return newUpdatesStream(nil, nil), nil
}

func (f *fakeLedger) ResolveActAndReadParties(ctx context.Context) ([]string, error) {
	if f.ResolveActAndReadPartiesFn != nil {
		return f.ResolveActAndReadPartiesFn(ctx)
	}
	return nil, nil
}

func (f *fakeLedger) ListKnownParties(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
	if f.ListKnownPartiesFn != nil {
		return f.ListKnownPartiesFn(ctx)
	}
	return &adminv2.ListKnownPartiesResponse{}, nil
}

func (f *fakeLedger) GrantUserActAndReadAs(ctx context.Context, userID string, parties []string) error {
	if f.GrantUserActAndReadAsFn != nil {
		return f.GrantUserActAndReadAsFn(ctx, userID, parties)
	}
	return nil
}

func (f *fakeLedger) GrantUserActAndReadAsAnyParty(ctx context.Context, userID string) error {
	return nil
}

func (f *fakeLedger) ListKnownPackages(ctx context.Context) (*adminv2.ListKnownPackagesResponse, error) {
	if f.ListKnownPackagesFn != nil {
		return f.ListKnownPackagesFn(ctx)
	}
	return &adminv2.ListKnownPackagesResponse{
		PackageDetails: []*adminv2.PackageDetails{
			{Name: "splice-api-token-holding-v1"},
			{Name: "splice-api-token-holding-v2"},
		},
	}, nil
}

func newStream(items []*lapiv2.GetActiveContractsResponse, termErr error) <-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse] {
	out := make(chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], len(items)+1)
	for _, it := range items {
		out <- ledger.StreamItem[*lapiv2.GetActiveContractsResponse]{Value: it}
	}
	if termErr != nil {
		out <- ledger.StreamItem[*lapiv2.GetActiveContractsResponse]{Err: termErr}
	}
	close(out)
	return out
}

func newUpdatesStream(items []*lapiv2.GetUpdatesResponse, termErr error) <-chan ledger.StreamItem[*lapiv2.GetUpdatesResponse] {
	out := make(chan ledger.StreamItem[*lapiv2.GetUpdatesResponse], len(items)+1)
	for _, it := range items {
		out <- ledger.StreamItem[*lapiv2.GetUpdatesResponse]{Value: it}
	}
	if termErr != nil {
		out <- ledger.StreamItem[*lapiv2.GetUpdatesResponse]{Err: termErr}
	}
	close(out)
	return out
}

func withFakeDial(tb interface {
	Helper()
	Cleanup(func())
}, fake *fakeLedger) {
	tb.Helper()
	prev := dialLedgerFn
	dialLedgerFn = func(ctx context.Context, conn LedgerConn) (LedgerClient, func(), error) {
		return fake, func() {}, nil
	}
	tb.Cleanup(func() { dialLedgerFn = prev })
}

func emptyActiveContract() *lapiv2.GetActiveContractsResponse {
	return &lapiv2.GetActiveContractsResponse{
		ContractEntry: &lapiv2.GetActiveContractsResponse_ActiveContract{
			ActiveContract: &lapiv2.ActiveContract{},
		},
	}
}
