package ledger

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

var ErrUnknownSynchronizer = errors.New("unknown synchronizer")

type ConnectedSynchronizer struct {
	Alias      string
	ID         string
	Permission lapiv2.ParticipantPermission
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
		out = append(out, ConnectedSynchronizer{
			Alias:      s.GetSynchronizerAlias(),
			ID:         s.GetSynchronizerId(),
			Permission: s.GetPermission(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out, nil
}

func ResolveSynchronizer(connected []ConnectedSynchronizer, ref string) (ConnectedSynchronizer, error) {
	for _, s := range connected {
		if s.ID == ref || s.Alias == ref {
			return s, nil
		}
	}
	names := make([]string, 0, len(connected))
	for _, s := range connected {
		names = append(names, s.Alias)
	}
	if len(names) == 0 {
		return ConnectedSynchronizer{}, fmt.Errorf("%w %q: the participant is not connected to any synchronizer", ErrUnknownSynchronizer, ref)
	}
	return ConnectedSynchronizer{}, fmt.Errorf("%w %q: connected synchronizers are %s", ErrUnknownSynchronizer, ref, strings.Join(names, ", "))
}
