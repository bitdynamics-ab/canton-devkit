package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"
)

const (
	TransferVersionV1 = "v1"
	TransferVersionV2 = "v2"
)

type TransferKind string

const (
	TransferKindDirect TransferKind = "Direct"
	TransferKindOffer  TransferKind = "Offer"
	TransferKindSelf   TransferKind = "Self"
)

type InstrumentID struct {
	Admin string `json:"admin"`
	ID    string `json:"id"`
}

type Account struct {
	Owner    *string `json:"owner"`
	Provider *string `json:"provider"`
	ID       string  `json:"id"`
}

func NewOwnedAccount(party string) Account {
	return Account{Owner: &party}
}

type TransferArgs struct {
	Version          string       `json:"-"`
	Sender           Account      `json:"sender"`
	Receiver         Account      `json:"receiver"`
	Amount           string       `json:"amount"`
	InstrumentID     InstrumentID `json:"instrumentId"`
	RequestedAt      time.Time    `json:"requestedAt"`
	ExecuteBefore    time.Time    `json:"executeBefore"`
	InputHoldingCids []string     `json:"inputHoldingCids"`
	Meta             Metadata     `json:"meta"`
}

func partyOf(a Account) string {
	if a.Owner != nil {
		return *a.Owner
	}
	return ""
}

// MarshalJSON emits the generation-correct `transfer` shape. The
// registry decodes this against the real Daml choice signature, so the
// sender/receiver type must match the vetted package's generation.
func (t TransferArgs) MarshalJSON() ([]byte, error) {
	out := map[string]any{
		"amount":           t.Amount,
		"instrumentId":     t.InstrumentID,
		"requestedAt":      t.RequestedAt,
		"executeBefore":    t.ExecuteBefore,
		"inputHoldingCids": t.InputHoldingCids,
		"meta":             t.Meta,
	}
	if t.Version == TransferVersionV1 {
		// V1 (CIP-0056): sender/receiver are bare Party.
		out["sender"] = partyOf(t.Sender)
		out["receiver"] = partyOf(t.Receiver)
	} else {
		// V2 (CIP-0112): sender/receiver are Account records.
		out["sender"] = t.Sender
		out["receiver"] = t.Receiver
	}
	return json.Marshal(out)
}

type Metadata struct {
	Values map[string]string `json:"values"`
}

type ExtraArgs struct {
	Context Metadata `json:"context"`
	Meta    Metadata `json:"meta"`
}

type TransferFactoryRequest struct {
	ChoiceArguments TransferFactoryChoiceArgs `json:"choiceArguments"`
}

type TransferFactoryChoiceArgs struct {
	Version string `json:"-"`

	ExpectedAdmin string       `json:"-"`
	Transfer      TransferArgs `json:"transfer"`
	Actors        []string     `json:"actors"`
	ExtraArgs     ExtraArgs    `json:"extraArgs"`
}

func (a TransferFactoryChoiceArgs) MarshalJSON() ([]byte, error) {
	tr := a.Transfer
	tr.Version = a.Version
	if a.Version == TransferVersionV1 {
		// V1 (CIP-0056): { expectedAdmin, transfer, extraArgs }.
		return json.Marshal(map[string]any{
			"expectedAdmin": a.ExpectedAdmin,
			"transfer":      tr,
			"extraArgs":     a.ExtraArgs,
		})
	}
	// V2 (CIP-0112): { transfer, actors, extraArgs }.
	return json.Marshal(map[string]any{
		"transfer":  tr,
		"actors":    a.Actors,
		"extraArgs": a.ExtraArgs,
	})
}

type DisclosedContract struct {
	ContractID       string `json:"contractId"`
	CreatedEventBlob string `json:"createdEventBlob"`
	SynchronizerID   string `json:"synchronizerId"`
}

type TransferFactoryResponse struct {
	FactoryID     string                `json:"factoryId"`
	TransferKind  TransferKind          `json:"transferKind"`
	ChoiceContext ChoiceContextResponse `json:"choiceContext"`
}

func (r *TransferFactoryResponse) ChoiceContextData() map[string]any {
	return r.ChoiceContext.ChoiceContextData
}

func (r *TransferFactoryResponse) DisclosedContractsList() []DisclosedContract {
	return r.ChoiceContext.DisclosedContracts
}

// ChoiceContextRequest is the body POST'd to the per-instruction
// choice-context endpoints. Per the OpenAPI GetChoiceContextRequest
// schema, `meta` is a flat string→string map (additionalProperties:
// string) — NOT the {values:...} Metadata wrapper the on-ledger
// records use. Empty map serialises to `{}`, which the registry
// accepts.
type ChoiceContextRequest struct {
	Meta map[string]string `json:"meta"`
}

type ChoiceContextResponse struct {
	ChoiceContextData  map[string]any      `json:"choiceContextData"`
	DisclosedContracts []DisclosedContract `json:"disclosedContracts"`
}

func (c *Client) transferFactoryPath() string {
	return fmt.Sprintf("/registry/transfer-instruction/%s/transfer-factory", c.versionSeg())
}

func (c *Client) choiceContextPath(kind, instructionID string) string {
	return fmt.Sprintf("/registry/transfer-instruction/%s/%s/choice-contexts/%s",
		c.versionSeg(), url.PathEscape(instructionID), kind)
}

func (c *Client) versionSeg() string {
	if c.version == "" {
		return "v2"
	}
	return c.version
}

func (c *Client) GetTransferFactory(ctx context.Context, req TransferFactoryRequest) (*TransferFactoryResponse, error) {
	var out TransferFactoryResponse
	if err := c.doJSON(ctx, "POST", c.transferFactoryPath(), req, &out); err != nil {
		return nil, fmt.Errorf("GetTransferFactory: %w", err)
	}
	return &out, nil
}

func (c *Client) GetAcceptChoiceContext(ctx context.Context, instructionID string, req ChoiceContextRequest) (*ChoiceContextResponse, error) {
	if instructionID == "" {
		return nil, fmt.Errorf("GetAcceptChoiceContext: instructionID is required")
	}
	var out ChoiceContextResponse

	path := c.choiceContextPath("accept", instructionID)
	if err := c.doJSON(ctx, "POST", path, req, &out); err != nil {
		return nil, fmt.Errorf("GetAcceptChoiceContext: %w", err)
	}
	return &out, nil
}

func (c *Client) GetRejectChoiceContext(ctx context.Context, instructionID string, req ChoiceContextRequest) (*ChoiceContextResponse, error) {
	if instructionID == "" {
		return nil, fmt.Errorf("GetRejectChoiceContext: instructionID is required")
	}
	var out ChoiceContextResponse
	path := c.choiceContextPath("reject", instructionID)
	if err := c.doJSON(ctx, "POST", path, req, &out); err != nil {
		return nil, fmt.Errorf("GetRejectChoiceContext: %w", err)
	}
	return &out, nil
}

func (c *Client) GetWithdrawChoiceContext(ctx context.Context, instructionID string, req ChoiceContextRequest) (*ChoiceContextResponse, error) {
	if instructionID == "" {
		return nil, fmt.Errorf("GetWithdrawChoiceContext: instructionID is required")
	}
	var out ChoiceContextResponse
	path := c.choiceContextPath("withdraw", instructionID)
	if err := c.doJSON(ctx, "POST", path, req, &out); err != nil {
		return nil, fmt.Errorf("GetWithdrawChoiceContext: %w", err)
	}
	return &out, nil
}
