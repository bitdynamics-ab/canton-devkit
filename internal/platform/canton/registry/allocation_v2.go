package registry

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type SettlementInfo struct {
	Executors []string `json:"executors"`
	ID        string   `json:"id"`
	Cid       *string  `json:"cid"`
	Meta      Metadata `json:"meta"`
}

type Reference struct {
	ID  string  `json:"id"`
	Cid *string `json:"cid"`
}

type TransferLegSide struct {
	TransferLegID string   `json:"transferLegId"`
	Side          string   `json:"side"`
	Otherside     Account  `json:"otherside"`
	Amount        string   `json:"amount"`
	InstrumentID  string   `json:"instrumentId"`
	Meta          Metadata `json:"meta"`
}

type TransferLeg struct {
	Sender       Account      `json:"sender"`
	Receiver     Account      `json:"receiver"`
	Amount       string       `json:"amount"`
	InstrumentID InstrumentID `json:"instrumentId"`
	Meta         Metadata     `json:"meta"`
}

type AllocationSpecification struct {
	Admin              string            `json:"admin"`
	Authorizer         Account           `json:"authorizer"`
	TransferLegSides   []TransferLegSide `json:"transferLegSides"`
	SettlementDeadline *time.Time        `json:"settlementDeadline"`

	NextIterationFunding map[string]string `json:"nextIterationFunding"`
	Committed            bool              `json:"committed"`
	Meta                 Metadata          `json:"meta"`
}

type AllocationFactoryChoiceArgs struct {
	Settlement       SettlementInfo          `json:"settlement"`
	Allocation       AllocationSpecification `json:"allocation"`
	RequestedAt      time.Time               `json:"requestedAt"`
	InputHoldingCids []string                `json:"inputHoldingCids"`
	Actors           []string                `json:"actors"`
	ExtraArgs        ExtraArgs               `json:"extraArgs"`
}

type AllocationFactoryRequest struct {
	ChoiceArguments AllocationFactoryChoiceArgs `json:"choiceArguments"`
}

type AllocationFactoryResponse struct {
	FactoryID     string                `json:"factoryId"`
	ChoiceContext ChoiceContextResponse `json:"choiceContext"`
}

func (r *AllocationFactoryResponse) ChoiceContextData() map[string]any {
	return r.ChoiceContext.ChoiceContextData
}

func (r *AllocationFactoryResponse) DisclosedContractsList() []DisclosedContract {
	return r.ChoiceContext.DisclosedContracts
}

type SettlementFactoryResponse struct {
	FactoryID     string                `json:"factoryId"`
	ChoiceContext ChoiceContextResponse `json:"choiceContext"`
}

func (r *SettlementFactoryResponse) ChoiceContextData() map[string]any {
	return r.ChoiceContext.ChoiceContextData
}

func (r *SettlementFactoryResponse) DisclosedContractsList() []DisclosedContract {
	return r.ChoiceContext.DisclosedContracts
}

func (c *Client) GetAllocationFactory(ctx context.Context, path string, req AllocationFactoryRequest) (*AllocationFactoryResponse, error) {
	var out AllocationFactoryResponse
	if err := c.doJSON(ctx, "POST", path, req, &out); err != nil {
		return nil, fmt.Errorf("GetAllocationFactory: %w", err)
	}
	return &out, nil
}

func (c *Client) GetSettlementFactory(ctx context.Context, path string) (*SettlementFactoryResponse, error) {
	var out SettlementFactoryResponse
	if err := c.doJSON(ctx, "GET", path, nil, &out); err != nil {
		return nil, fmt.Errorf("GetSettlementFactory: %w", err)
	}
	return &out, nil
}

func (c *Client) GetAllocationChoiceContext(ctx context.Context, pathTemplate, id string, req ChoiceContextRequest) (*ChoiceContextResponse, error) {
	if id == "" {
		return nil, fmt.Errorf("GetAllocationChoiceContext: id is required")
	}
	var out ChoiceContextResponse
	if err := c.doJSON(ctx, "POST", substituteID(pathTemplate, id), req, &out); err != nil {
		return nil, fmt.Errorf("GetAllocationChoiceContext: %w", err)
	}
	return &out, nil
}

func substituteID(pathTemplate, id string) string {
	open := strings.IndexByte(pathTemplate, '{')
	if open < 0 {
		return pathTemplate
	}
	close := strings.IndexByte(pathTemplate[open:], '}')
	if close < 0 {
		return pathTemplate
	}
	close += open
	return pathTemplate[:open] + url.PathEscape(id) + pathTemplate[close+1:]
}
