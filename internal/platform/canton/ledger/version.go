package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func (c *Client) LedgerApiVersion(ctx context.Context) (*lapiv2.GetLedgerApiVersionResponse, error) {
	resp, err := c.version.GetLedgerApiVersion(ctx, &lapiv2.GetLedgerApiVersionRequest{})
	if err != nil {
		return nil, fmt.Errorf("ledger.LedgerApiVersion: %w", err)
	}
	return resp, nil
}
