package token

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type lateContract struct {
	missing int
	err     error
	reads   int
}

func (l *lateContract) EventsByContractId(_ context.Context, req *lapiv2.GetEventsByContractIdRequest) (*lapiv2.GetEventsByContractIdResponse, error) {
	if l.reads++; l.reads <= l.missing {
		return nil, fmt.Errorf("ledger.EventsByContractId: %w", status.Error(codes.NotFound, "CONTRACT_EVENTS_NOT_FOUND "+req.GetContractId()))
	}
	return &lapiv2.GetEventsByContractIdResponse{}, l.err
}

func shortContractWait(t *testing.T) {
	t.Helper()
	limit, pause := contractWaitLimit, contractWaitPause
	t.Cleanup(func() { contractWaitLimit, contractWaitPause = limit, pause })
	contractWaitLimit, contractWaitPause = 50*time.Millisecond, time.Millisecond
}

func TestAwaitContract(t *testing.T) {
	shortContractWait(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		ledger lateContract
		reads  int
	}{
		"already there":                {lateContract{}, 1},
		"arrives later":                {lateContract{missing: 3}, 4},
		"another error is not awaited": {lateContract{err: status.Error(codes.PermissionDenied, "no")}, 1},
	} {
		if err := awaitContract(ctx, &tc.ledger, "app-user", "00ab"); err != nil || tc.ledger.reads != tc.reads {
			t.Errorf("%s: %v after %d reads", name, err, tc.ledger.reads)
		}
	}

	never := &lateContract{missing: 1_000_000}
	err := awaitContract(ctx, never, "app-user", "00ab")
	if err == nil || !strings.Contains(err.Error(), "validator app-user still does not know contract 00ab after 50ms") || status.Code(err) != codes.NotFound || never.reads < 2 {
		t.Errorf("never arrives: %v after %d reads", err, never.reads)
	}

	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := awaitContract(stopped, &lateContract{missing: 1_000_000}, "app-user", "00ab"); !errors.Is(err, context.Canceled) {
		t.Errorf("interrupted: %v", err)
	}
}
