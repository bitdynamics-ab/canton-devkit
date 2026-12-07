package ledger

import (
	"context"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type CompletionsRequest struct {
	UserId string

	Parties []string

	BeginExclusive int64
}

func (c *Client) Completions(ctx context.Context, req CompletionsRequest) (<-chan StreamItem[*lapiv2.CompletionStreamResponse], error) {
	r := &lapiv2.CompletionStreamRequest{
		UserId:         req.UserId,
		Parties:        req.Parties,
		BeginExclusive: req.BeginExclusive,
	}
	return pumpStream(ctx, func(ctx context.Context) (streamReceiver[*lapiv2.CompletionStreamResponse], error) {
		return c.cmdComplete.CompletionStream(ctx, r)
	})
}
