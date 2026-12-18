package token

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func liveOpts(instance, role string) BalanceOptions {
	return BalanceOptions{
		Instance: instance,
		Role:     role,
		Endpoint: "fake:0",
		Insecure: true,
	}
}

func TestRunBalanceLive_NoPartiesReturnsEmpty(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	fake := &fakeLedger{
		ListKnownPartiesFn: func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return &adminv2.ListKnownPartiesResponse{}, nil
		},
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			t.Fatal("ActiveContracts should not be reached when no parties resolve")
			return nil, nil
		},
	}
	withFakeDial(t, fake)

	rows, truncated, err := runBalanceLive(context.Background(), liveOpts("demo", "app-user"))
	if err != nil {
		t.Fatalf("runBalanceLive: %v (want nil — no parties is not an error)", err)
	}
	if rows != nil {
		t.Errorf("rows = %v; want nil", rows)
	}
	if truncated {
		t.Errorf("truncated = true; want false on empty path")
	}
}

func TestRunBalanceLive_StreamErrorIsWrapped(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	streamErr := status.Error(codes.PermissionDenied, "no readAs grant for party x")
	fake := &fakeLedger{
		ListKnownPartiesFn: func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return &adminv2.ListKnownPartiesResponse{
				PartyDetails: []*adminv2.PartyDetails{
					{Party: "app_user_alice", IsLocal: true},
				},
			}, nil
		},
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			return newStream(nil, streamErr), nil
		},
	}
	withFakeDial(t, fake)

	_, _, err := runBalanceLive(context.Background(), liveOpts("demo", "app-user"))
	if err == nil {
		t.Fatal("runBalanceLive: got nil error; want stream error")
	}
	if !strings.Contains(err.Error(), "ACS stream:") {
		t.Errorf("error not wrapped under 'ACS stream:': %v", err)
	}
	if st, ok := status.FromError(errors.Unwrap(err)); !ok || st.Code() != codes.PermissionDenied {
		t.Errorf("wrapped error lost PermissionDenied code: %v", err)
	}
}

func TestRunBalanceLive_PermissionDeniedOnLocalParties(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	denied := status.Error(codes.PermissionDenied, "user lacks ParticipantAdmin")
	fake := &fakeLedger{
		ListKnownPartiesFn: func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return nil, denied
		},
	}
	withFakeDial(t, fake)

	_, _, err := runBalanceLive(context.Background(), liveOpts("demo", "app-user"))
	if err == nil {
		t.Fatal("runBalanceLive: got nil error; want PermissionDenied")
	}
	if !strings.Contains(err.Error(), "discover local parties") {
		t.Errorf("error not wrapped under 'discover local parties': %v", err)
	}
	if st, ok := status.FromError(errors.Unwrap(err)); !ok || st.Code() != codes.PermissionDenied {
		t.Errorf("wrapped error lost PermissionDenied: %v", err)
	}
}

func TestRunBalanceLive_TruncatesAtCap(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	items := make([]*lapiv2.GetActiveContractsResponse, maxWorkspaceScan+1)
	for i := range items {
		items[i] = emptyActiveContract()
	}
	fake := &fakeLedger{
		ListKnownPartiesFn: func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return &adminv2.ListKnownPartiesResponse{
				PartyDetails: []*adminv2.PartyDetails{
					{Party: "app_user_alice", IsLocal: true},
				},
			}, nil
		},
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			return newStream(items, nil), nil
		},
	}
	withFakeDial(t, fake)

	_, truncated, err := runBalanceLive(context.Background(), liveOpts("demo", "app-user"))
	if err != nil {
		t.Fatalf("runBalanceLive: %v", err)
	}
	if !truncated {
		t.Errorf("truncated = false; want true after streaming %d items (cap %d)",
			len(items), maxWorkspaceScan)
	}
}
