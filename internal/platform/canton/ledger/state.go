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

func (c *Client) ConnectedSynchronizers(ctx context.Context, party string) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	resp, err := c.state.GetConnectedSynchronizers(ctx, &lapiv2.GetConnectedSynchronizersRequest{Party: party})
	if err != nil {
		return nil, fmt.Errorf("ledger.ConnectedSynchronizers: %w", err)
	}
	return resp, nil
}

func (c *Client) ParticipantSynchronizers(ctx context.Context) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	self, err := c.GetParticipantId(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.state.GetConnectedSynchronizers(ctx, &lapiv2.GetConnectedSynchronizersRequest{ParticipantId: self.GetParticipantId()})
	if err != nil {
		return nil, fmt.Errorf("ledger.ParticipantSynchronizers: %w", err)
	}
	return resp, nil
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
