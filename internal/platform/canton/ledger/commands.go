package ledger

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func (c *Client) Submit(ctx context.Context, req *lapiv2.SubmitRequest) (*lapiv2.SubmitResponse, error) {
	resp, err := c.cmdSubmit.Submit(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.Submit: %w", err)
	}
	return resp, nil
}

func (c *Client) SubmitAndWaitForTransaction(ctx context.Context, req *lapiv2.SubmitAndWaitForTransactionRequest) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	resp, err := c.cmd.SubmitAndWaitForTransaction(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.SubmitAndWaitForTransaction: %w", err)
	}
	return resp, nil
}

func (c *Client) SubmitAndWait(ctx context.Context, req *lapiv2.SubmitAndWaitRequest) (*lapiv2.SubmitAndWaitResponse, error) {
	resp, err := c.cmd.SubmitAndWait(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.SubmitAndWait: %w", err)
	}
	return resp, nil
}
