package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type ActiveContractsRequest struct {
	ActiveAtOffset int64
	EventFormat    *lapiv2.EventFormat
}

func (c *Client) ActiveContracts(ctx context.Context, req ActiveContractsRequest) (<-chan StreamItem[*lapiv2.GetActiveContractsResponse], error) {
	r := &lapiv2.GetActiveContractsRequest{
		ActiveAtOffset: req.ActiveAtOffset,
		EventFormat:    req.EventFormat,
	}
	return pumpStream(ctx, func(ctx context.Context) (streamReceiver[*lapiv2.GetActiveContractsResponse], error) {
		return c.state.GetActiveContracts(ctx, r)
	})
}

type LedgerEnd struct {
	Offset int64
}

func (c *Client) LedgerEnd(ctx context.Context) (LedgerEnd, error) {
	resp, err := c.state.GetLedgerEnd(ctx, &lapiv2.GetLedgerEndRequest{})
	if err != nil {
		return LedgerEnd{}, fmt.Errorf("ledger.LedgerEnd: %w", err)
	}
	return LedgerEnd{Offset: resp.GetOffset()}, nil
}
