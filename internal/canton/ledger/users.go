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
		return nil, fmt.Errorf("ledger.GetUser: %w", err)
	}
	return resp.GetUser(), nil
}

func (c *Client) CreateUser(ctx context.Context, user *adminv2.User, rights []*adminv2.Right) (*adminv2.User, error) {
	resp, err := c.userMgmt.CreateUser(ctx, &adminv2.CreateUserRequest{User: user, Rights: rights})
	if err != nil {
		return nil, fmt.Errorf("ledger.CreateUser: %w", err)
	}
	return resp.GetUser(), nil
}

func (c *Client) GrantUserRights(ctx context.Context, id string, rights []*adminv2.Right) ([]*adminv2.Right, error) {
	if len(rights) == 0 {
		return nil, nil
	}
	resp, err := c.userMgmt.GrantUserRights(ctx, &adminv2.GrantUserRightsRequest{UserId: id, Rights: rights})
	if err != nil {
		return nil, fmt.Errorf("ledger.GrantUserRights: %w", err)
	}
	return resp.GetNewlyGrantedRights(), nil
}
