package ledger

import (
	"context"
	"fmt"
	"slices"
	"strings"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type ConnectedSynchronizer struct {
	Alias string
	ID    string
}

func (c *Client) ConnectedSynchronizersFor(ctx context.Context, party string) ([]ConnectedSynchronizer, error) {
	return c.connectedSynchronizers(ctx, &lapiv2.GetConnectedSynchronizersRequest{Party: party})
}

func (c *Client) ConnectedSynchronizersAll(ctx context.Context) ([]ConnectedSynchronizer, error) {
	id, err := c.GetParticipantId(ctx)
	if err != nil {
		return nil, err
	}
	return c.connectedSynchronizers(ctx, &lapiv2.GetConnectedSynchronizersRequest{ParticipantId: id.GetParticipantId()})
}

func (c *Client) connectedSynchronizers(ctx context.Context, req *lapiv2.GetConnectedSynchronizersRequest) ([]ConnectedSynchronizer, error) {
	resp, err := c.state.GetConnectedSynchronizers(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ledger.ConnectedSynchronizers: %w", err)
	}
	out := make([]ConnectedSynchronizer, 0, len(resp.GetConnectedSynchronizers()))
	for _, s := range resp.GetConnectedSynchronizers() {
		out = append(out, ConnectedSynchronizer{Alias: s.GetSynchronizerAlias(), ID: s.GetSynchronizerId()})
	}
	slices.SortFunc(out, func(a, b ConnectedSynchronizer) int { return strings.Compare(a.Alias, b.Alias) })
	return out, nil
}
