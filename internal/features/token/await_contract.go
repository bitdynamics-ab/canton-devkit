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
	wait, cancel := context.WithTimeout(ctx, contractWaitLimit)
	defer cancel()
	var missing, unanswered error
	for {
		_, err := ledger.EventsByContractId(wait, &lapiv2.GetEventsByContractIdRequest{
			ContractId:  cid,
			EventFormat: &lapiv2.EventFormat{FiltersForAnyParty: &lapiv2.Filters{}},
		})
		switch code := status.Code(err); {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil:
			return nil
		case code == codes.NotFound:
			missing = err
		case code == codes.DeadlineExceeded:
			unanswered = err
		default:
			return nil
		}
		select {
		case <-wait.Done():
		case <-time.After(contractWaitPause):
			continue
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case missing == nil:
			return fmt.Errorf("validator %s did not answer within %s when asked for contract %s: %w", validator, contractWaitLimit, cid, unanswered)
		}
		return fmt.Errorf("validator %s still does not know contract %s after %s: %w", validator, cid, contractWaitLimit, missing)
	}
}
