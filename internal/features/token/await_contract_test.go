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
	silent  bool
	reads   int
}

func (l *lateContract) EventsByContractId(ctx context.Context, req *lapiv2.GetEventsByContractIdRequest) (*lapiv2.GetEventsByContractIdResponse, error) {
	l.reads++
	if l.silent {
		<-ctx.Done()
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("ledger.EventsByContractId: %w", status.FromContextError(ctx.Err()).Err())
	}
	if l.reads <= l.missing {
		return nil, fmt.Errorf("ledger.EventsByContractId: %w", status.Error(codes.NotFound, "CONTRACT_EVENTS_NOT_FOUND "+req.GetContractId()))
	}
	return &lapiv2.GetEventsByContractIdResponse{}, l.err
}

func setContractWait(t *testing.T, limit, pause time.Duration) {
	t.Helper()
	oldLimit, oldPause := contractWaitLimit, contractWaitPause
	t.Cleanup(func() { contractWaitLimit, contractWaitPause = oldLimit, oldPause })
	contractWaitLimit, contractWaitPause = limit, pause
}

func TestAwaitContract(t *testing.T) {
	setContractWait(t, 500*time.Millisecond, time.Millisecond)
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
	if err == nil || !strings.Contains(err.Error(), "validator app-user still does not know contract 00ab after 500ms") || status.Code(err) != codes.NotFound || never.reads < 2 {
		t.Errorf("never arrives: %v after %d reads", err, never.reads)
	}

	if err := awaitContract(ctx, &lateContract{silent: true}, "app-user", "00ab"); status.Code(err) != codes.DeadlineExceeded || !strings.Contains(err.Error(), "validator app-user did not answer within 500ms") {
		t.Errorf("no answer: %v", err)
	}

	overloaded := &lateContract{err: status.Error(codes.DeadlineExceeded, "the server is overloaded")}
	if err := awaitContract(ctx, overloaded, "app-user", "00ab"); status.Code(err) != codes.DeadlineExceeded || overloaded.reads < 2 {
		t.Errorf("the server gives up: %v after %d reads", err, overloaded.reads)
	}
}

func TestAwaitContract_StopsWhenInterrupted(t *testing.T) {
	setContractWait(t, time.Minute, time.Minute)
	for name, ledger := range map[string]*lateContract{"waiting": {missing: 1_000_000}, "asking": {silent: true}} {
		stopped, cancel := context.WithCancel(context.Background())
		time.AfterFunc(5*time.Millisecond, cancel)
		if err := awaitContract(stopped, ledger, "app-user", "00ab"); !errors.Is(err, context.Canceled) {
			t.Errorf("interrupted while %s: %v", name, err)
		}
	}
}
