package ledger

import (
	"context"
	"fmt"

	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

func (c *Client) GetParties(ctx context.Context, parties []string) ([]*adminv2.PartyDetails, error) {
	resp, err := c.partyMgmt.GetParties(ctx, &adminv2.GetPartiesRequest{Parties: parties})
	if err != nil {
		return nil, fmt.Errorf("ledger.GetParties: %w", err)
	}
	return resp.GetPartyDetails(), nil
}

func (c *Client) GetUser(ctx context.Context, id string) (*adminv2.User, error) {
	resp, err := c.userMgmt.GetUser(ctx, &adminv2.GetUserRequest{UserId: id})
	if err != nil {
		return nil, fmt.Errorf("ledger.GetUser(%q): %w", id, err)
	}
	return resp.GetUser(), nil
}

func (c *Client) CreateUser(ctx context.Context, user *adminv2.User) error {
	if _, err := c.userMgmt.CreateUser(ctx, &adminv2.CreateUserRequest{User: user}); err != nil {
		return fmt.Errorf("ledger.CreateUser(%q): %w", user.GetId(), err)
	}
	return nil
}
