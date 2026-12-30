package token

import (
	"context"
	"fmt"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	contractWaitLimit = 10 * time.Second
	contractWaitPause = 100 * time.Millisecond
)

func awaitContract(ctx context.Context, ledger contractEventReader, validator, cid string) error {
	deadline := time.Now().Add(contractWaitLimit)
	for {
		_, err := ledger.EventsByContractId(ctx, &lapiv2.GetEventsByContractIdRequest{
			ContractId:  cid,
			EventFormat: &lapiv2.EventFormat{FiltersForAnyParty: &lapiv2.Filters{}},
		})
		if status.Code(err) != codes.NotFound {
			return nil
		}
		if time.Now().Add(contractWaitPause).After(deadline) {
			return fmt.Errorf("validator %s still does not know contract %s after %s: %w", validator, cid, contractWaitLimit, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(contractWaitPause):
		}
	}
}
