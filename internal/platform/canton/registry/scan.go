package registry

import "context"

type DSOResponse struct {
	DsoParty string `json:"dso_party_id"`
}

func (c *Client) GetDsoInfo(ctx context.Context) (*DSOResponse, error) {
	var resp DSOResponse
	if err := c.doJSON(ctx, "GET", "/api/scan/v0/dso", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
