package types

type ResolvedEndpoint struct {
	Endpoint    string `json:"endpoint"`
	Role        string `json:"role"`
	Participant string `json:"participant"`
}

type TokenRef struct {
	Name     string `json:"name"`
	Symbol   string `json:"symbol"`
	Decimals int    `json:"decimals"`
	// Kept as a string, not float/big.Int, to preserve Daml Decimal's fixed precision.
	InitialSupply string `json:"initial_supply"`
	IssuerParty   string `json:"issuer_party"`
	InstrumentID  string `json:"instrument_id"`
	CreatedAt     string `json:"created_at"`
	Status        string `json:"status"`
}

type TokenCreateResponse struct {
	SchemaVersion int `json:"schema_version"`
	TokenRef
	VettedRoles []string `json:"vetted_roles,omitempty"`
}

type InstrumentRef struct {
	Admin        string `json:"admin"`
	InstrumentID string `json:"instrument_id"`
	Name         string `json:"name,omitempty"`
	Symbol       string `json:"symbol,omitempty"`
	Decimals     int    `json:"decimals,omitempty"`
	Standard     string `json:"standard,omitempty"`
	Generation   string `json:"generation,omitempty"`
	OnLedger     bool   `json:"on_ledger"`
}

type TokenListResponse struct {
	SchemaVersion int `json:"schema_version"`
	ResolvedEndpoint
	Instruments *[]InstrumentRef `json:"instruments,omitempty"`
	Tokens      *[]TokenRef      `json:"tokens,omitempty"`
}

type TokenIdentityResponse struct {
	SchemaVersion  int      `json:"schema_version"`
	Instance       string   `json:"instance"`
	AvailableRoles []string `json:"available_roles"`
	CurrentRole    string   `json:"current_role"`
}

type TokenCreateRequest struct {
	Name          string `json:"name"`
	Symbol        string `json:"symbol"`
	Decimals      int    `json:"decimals"`
	InitialSupply string `json:"initial_supply"`
	Issuer        string `json:"issuer"`
}

type HoldingSource string

const (
	HoldingSourceLedger   HoldingSource = "ledger"
	HoldingSourceRegistry HoldingSource = "registry"
)

type TokenHolding struct {
	InstrumentSymbol string        `json:"instrument_symbol,omitempty"`
	InstrumentID     string        `json:"instrument_id"`
	Party            string        `json:"party"`
	Amount           string        `json:"amount"`
	Source           HoldingSource `json:"source"`
}

type TokenHoldingsResponse struct {
	SchemaVersion int `json:"schema_version"`
	ResolvedEndpoint
	Source    HoldingSource  `json:"source"`
	Holdings  []TokenHolding `json:"holdings"`
	Truncated bool           `json:"truncated,omitempty"`
}

type TokenActivitySource string

const (
	ActivitySourceEventLog    TokenActivitySource = "event_log"
	ActivitySourceTransaction TokenActivitySource = "transaction"
)

type TokenActivityEvent struct {
	Source               TokenActivitySource `json:"source"`
	UpdateID             string              `json:"update_id"`
	Offset               int64               `json:"offset"`
	RecordTime           string              `json:"record_time"`
	InstrumentID         string              `json:"instrument_id"`
	Account              string              `json:"account"`
	Admin                string              `json:"admin"`
	ConsumedHoldingCount int                 `json:"consumed_holding_count"`
	CreatedHoldingCount  int                 `json:"created_holding_count"`
	TransferLegs         []TokenTransferLeg  `json:"transfer_legs"`
	Reason               string              `json:"reason,omitempty"`
}

type TokenTransferLeg struct {
	TransferLegID string `json:"transfer_leg_id"`
	Side          string `json:"side"`
	Otherside     string `json:"otherside"`
	Amount        string `json:"amount"`
	InstrumentID  string `json:"instrument_id"`
}

type AllocationStatus string

const (
	AllocationStatusPending   AllocationStatus = "pending"
	AllocationStatusReady     AllocationStatus = "ready"
	AllocationStatusSettled   AllocationStatus = "settled"
	AllocationStatusCancelled AllocationStatus = "cancelled"
	AllocationStatusWithdrawn AllocationStatus = "withdrawn"
)

type Allocation struct {
	ContractID         string             `json:"contract_id"`
	Status             AllocationStatus   `json:"status"`
	SettlementID       string             `json:"settlement_id"`
	Admin              string             `json:"admin"`
	Authorizer         string             `json:"authorizer"`
	Executors          []string           `json:"executors"`
	Committed          bool               `json:"committed"`
	SettlementDeadline string             `json:"settlement_deadline,omitempty"`
	TransferLegs       []TokenTransferLeg `json:"transfer_legs"`
	CreatedAt          string             `json:"created_at,omitempty"`
}

type AllocationSummary struct {
	ContractID   string           `json:"contract_id"`
	Status       AllocationStatus `json:"status"`
	SettlementID string           `json:"settlement_id"`
	Authorizer   string           `json:"authorizer"`
	LegCount     int              `json:"leg_count"`
	Committed    bool             `json:"committed"`
}

type AllocationsResponse struct {
	SchemaVersion int `json:"schema_version"`
	ResolvedEndpoint
	Allocations []AllocationSummary `json:"allocations"`
	Aliases     map[string]string   `json:"aliases"`
}

type TransferSummary struct {
	ContractID    string `json:"contract_id"`
	Sender        string `json:"sender"`
	Receiver      string `json:"receiver"`
	InstrumentID  string `json:"instrument_id"`
	Amount        string `json:"amount"`
	Generation    string `json:"generation"`
	RequestedAt   string `json:"requested_at,omitempty"`
	ExecuteBefore string `json:"execute_before,omitempty"`
}

type PendingTransfersResponse struct {
	SchemaVersion int `json:"schema_version"`
	ResolvedEndpoint
	PendingTransfers []TransferSummary `json:"pending_transfers"`
	Truncated        bool              `json:"truncated,omitempty"`
	Aliases          map[string]string `json:"aliases"`
}

type BatchActionResult struct {
	Kind   string `json:"kind"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

type BatchResult struct {
	UpdateID string              `json:"update_id"`
	Actions  []BatchActionResult `json:"actions"`
	OK       bool                `json:"ok"`
}
