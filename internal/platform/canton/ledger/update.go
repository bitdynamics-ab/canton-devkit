package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type UpdatesRequest struct {
	BeginExclusive int64

	EndInclusive *int64

	UpdateFormat *lapiv2.UpdateFormat
}

func (c *Client) Updates(ctx context.Context, req UpdatesRequest) (<-chan StreamItem[*lapiv2.GetUpdatesResponse], error) {
	r := &lapiv2.GetUpdatesRequest{
		BeginExclusive: req.BeginExclusive,
		EndInclusive:   req.EndInclusive,
		UpdateFormat:   req.UpdateFormat,
	}
	return pumpStream(ctx, func(ctx context.Context) (streamReceiver[*lapiv2.GetUpdatesResponse], error) {
		return c.update.GetUpdates(ctx, r)
	})
}

func (c *Client) UpdateByOffset(ctx context.Context, req *lapiv2.GetUpdateByOffsetRequest) (*lapiv2.GetUpdateResponse, error) {
	resp, err := c.update.GetUpdateByOffset(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.UpdateByOffset: %w", err)
	}
	return resp, nil
}

func (c *Client) UpdateById(ctx context.Context, req *lapiv2.GetUpdateByIdRequest) (*lapiv2.GetUpdateResponse, error) {
	resp, err := c.update.GetUpdateById(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.UpdateById: %w", err)
	}
	return resp, nil
}
