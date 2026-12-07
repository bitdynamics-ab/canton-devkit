package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func (c *Client) EventsByContractId(ctx context.Context, req *lapiv2.GetEventsByContractIdRequest) (*lapiv2.GetEventsByContractIdResponse, error) {
	resp, err := c.eventQuery.GetEventsByContractId(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.EventsByContractId: %w", err)
	}
	return resp, nil
}
