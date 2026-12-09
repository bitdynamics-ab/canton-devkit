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

func TestScanWorkspace_NoReadablePartiesReturnsEmpty(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	fake := &fakeLedger{
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			t.Fatal("ActiveContracts should not be reached when no parties resolve")
			return nil, nil
		},
	}
	withFakeDial(t, fake)

	ws, err := scanWorkspace(context.Background(), liveOpts("demo", "app-user"))
	if err != nil {
		t.Fatalf("scanWorkspace: %v (want nil — empty workspace, not error)", err)
	}
	if ws == nil {
		t.Fatal("scanWorkspace returned nil workspace; want empty &Workspace{}")
	}
	if len(ws.Holdings) != 0 || len(ws.Parties) != 0 {
		t.Errorf("workspace not empty: %+v", ws)
	}
}

func TestScanWorkspace_StreamErrorIsWrapped(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	streamErr := status.Error(codes.Unavailable, "participant restarting")
	fake := &fakeLedger{
		ResolveActAndReadPartiesFn: func(ctx context.Context) ([]string, error) {
			return []string{"app_user_alice"}, nil
		},
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			return newStream(nil, streamErr), nil
		},
	}
	withFakeDial(t, fake)

	_, err := scanWorkspace(context.Background(), liveOpts("demo", "app-user"))
	if err == nil {
		t.Fatal("scanWorkspace: got nil error; want stream error")
	}
	if !strings.Contains(err.Error(), "ACS stream:") {
		t.Errorf("error not wrapped under 'ACS stream:': %v", err)
	}
	if st, ok := status.FromError(errors.Unwrap(err)); !ok || st.Code() != codes.Unavailable {
		t.Errorf("wrapped error lost Unavailable code: %v", err)
	}
}

func TestScanWorkspace_PermissionDeniedOnResolveBubbles(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	denied := status.Error(codes.PermissionDenied, "JWT rejected")
	fake := &fakeLedger{
		ResolveActAndReadPartiesFn: func(ctx context.Context) ([]string, error) {
			return nil, denied
		},
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			t.Fatal("ActiveContracts should not be reached after resolve failure")
			return nil, nil
		},
	}
	withFakeDial(t, fake)

	_, err := scanWorkspace(context.Background(), liveOpts("demo", "app-user"))
	if err == nil {
		t.Fatal("scanWorkspace: got nil error; want PermissionDenied")
	}
	if !strings.Contains(err.Error(), "resolve readable parties") {
		t.Errorf("error not wrapped under 'resolve readable parties': %v", err)
	}
	if st, ok := status.FromError(errors.Unwrap(err)); !ok || st.Code() != codes.PermissionDenied {
		t.Errorf("wrapped error lost PermissionDenied: %v", err)
	}
}

func TestScanWorkspace_BestEffortGrantFailureDoesNotBlockScan(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	fake := &fakeLedger{
		GrantUserActAndReadAsFn: func(ctx context.Context, _ string, _ []string) error {
			return status.Error(codes.PermissionDenied, "no user-management right")
		},
		ResolveActAndReadPartiesFn: func(ctx context.Context) ([]string, error) {
			return []string{"app_user_alice"}, nil
		},
	}
	withFakeDial(t, fake)

	ws, err := scanWorkspace(context.Background(), liveOpts("demo", "app-user"))
	if err != nil {
		t.Fatalf("scanWorkspace: %v (best-effort grant failure should not propagate)", err)
	}
	if ws == nil {
		t.Fatal("scanWorkspace returned nil workspace")
	}
}

func TestScanWorkspace_TruncatesAtCap(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")

	items := make([]*lapiv2.GetActiveContractsResponse, maxWorkspaceScan+1)
	for i := range items {
		items[i] = emptyActiveContract()
	}
	fake := &fakeLedger{
		ResolveActAndReadPartiesFn: func(ctx context.Context) ([]string, error) {
			return []string{"app_user_alice"}, nil
		},
		ListKnownPartiesFn: func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return &adminv2.ListKnownPartiesResponse{
				PartyDetails: []*adminv2.PartyDetails{{Party: "app_user_alice", IsLocal: true}},
			}, nil
		},
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			return newStream(items, nil), nil
		},
	}
	withFakeDial(t, fake)

	ws, err := scanWorkspace(context.Background(), liveOpts("demo", "app-user"))
	if err != nil {
		t.Fatalf("scanWorkspace: %v", err)
	}
	if !ws.Truncated {
		t.Errorf("Truncated = false; want true after %d items (cap %d)",
			len(items), maxWorkspaceScan)
	}
}

func TestRunBalanceMatrix_NoEndpointReturnsInstanceError(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeLedger{
		ActiveContractsFn: func(ctx context.Context, _ ledger.ActiveContractsRequest) (<-chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse], error) {
			t.Fatal("ledger must not be dialled when the endpoint cannot resolve")
			return nil, nil
		},
	}
	withFakeDial(t, fake)

	_, err := RunBalanceMatrix(context.Background(), BalanceOptions{Instance: "down"})
	if err == nil {
		t.Fatal("RunBalanceMatrix: nil error; want instance-specific endpoint error")
	}
	if strings.Contains(err.Error(), "ledger endpoint is required") {
		t.Errorf("got generic dial guard, want instance-specific error: %v", err)
	}
	for _, want := range []string{`"down"`, "localnet up", "--endpoint"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err.Error(), want)
		}
	}
}

func TestRunBalanceMatrix_ExplicitEndpointSkipsGuard(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeLedger{
		ListKnownPartiesFn: func(ctx context.Context) (*adminv2.ListKnownPartiesResponse, error) {
			return &adminv2.ListKnownPartiesResponse{}, nil
		},
	}
	withFakeDial(t, fake)

	m, err := RunBalanceMatrix(context.Background(), BalanceOptions{
		Instance: "down",
		Endpoint: "fake:0",
		Insecure: true,
	})
	if err != nil {
		t.Fatalf("RunBalanceMatrix with explicit endpoint: %v", err)
	}
	if m == nil {
		t.Fatal("RunBalanceMatrix returned nil matrix; want empty *BalanceMatrix")
	}
}
