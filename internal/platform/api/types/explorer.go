package types

type ContractRow struct {
	ContractID     string         `json:"contract_id"`
	TemplateID     string         `json:"template_id"`
	Payload        map[string]any `json:"payload,omitempty"`
	Signatories    []string       `json:"signatories"`
	Observers      []string       `json:"observers"`
	CreatedAt      string         `json:"created_at,omitempty"`
	PackageName    string         `json:"package_name,omitempty"`
	PackageVersion string         `json:"package_version,omitempty"`
}

type ContractsListResponse struct {
	SchemaVersion int           `json:"schema_version"`
	Instance      string        `json:"instance"`
	Role          string        `json:"role,omitempty"`
	Participant   string        `json:"participant,omitempty"`
	Parties       []string      `json:"parties,omitempty"`
	LedgerEnd     int64         `json:"ledger_end"`
	Contracts     []ContractRow `json:"contracts"`
	Truncated     bool          `json:"truncated,omitempty"`
	Limit         int           `json:"limit,omitempty"`
}

type ContractDetail struct {
	ContractID     string         `json:"contract_id"`
	TemplateID     string         `json:"template_id,omitempty"`
	PackageName    string         `json:"package_name,omitempty"`
	Payload        map[string]any `json:"payload,omitempty"`
	Signatories    []string       `json:"signatories"`
	Observers      []string       `json:"observers"`
	CreatedAt      string         `json:"created_at,omitempty"`
	CreatedOffset  int64          `json:"created_offset,omitempty"`
	CreatedTxID    string         `json:"created_update_id,omitempty"`
	Archived       bool           `json:"archived"`
	ArchivedAt     string         `json:"archived_at,omitempty"`
	ArchivedOffset int64          `json:"archived_offset,omitempty"`
	ArchivedTxID   string         `json:"archived_update_id,omitempty"`
}

type ContractDetailResponse struct {
	SchemaVersion int            `json:"schema_version"`
	Instance      string         `json:"instance"`
	Role          string         `json:"role,omitempty"`
	Participant   string         `json:"participant,omitempty"`
	Contract      ContractDetail `json:"contract"`
}

type TransactionEvent struct {
	Kind       string   `json:"kind"`
	ContractID string   `json:"contract_id,omitempty"`
	Template   string   `json:"template,omitempty"`
	Witnesses  []string `json:"witnesses,omitempty"`
}

type TransactionRow struct {
	Kind         string             `json:"kind"`
	Offset       int64              `json:"offset"`
	UpdateID     string             `json:"update_id,omitempty"`
	WorkflowID   string             `json:"workflow_id,omitempty"`
	CommandID    string             `json:"command_id,omitempty"`
	RecordTime   string             `json:"record_time,omitempty"`
	Synchronizer string             `json:"synchronizer,omitempty"`
	EventCount   int                `json:"event_count,omitempty"`
	Events       []TransactionEvent `json:"events,omitempty"`
}

type TransactionsListResponse struct {
	SchemaVersion   int              `json:"schema_version"`
	Instance        string           `json:"instance"`
	Role            string           `json:"role,omitempty"`
	Participant     string           `json:"participant,omitempty"`
	Parties         []string         `json:"parties,omitempty"`
	LedgerEnd       int64            `json:"ledger_end"`
	Transactions    []TransactionRow `json:"transactions"`
	Count           int              `json:"count"`
	ScannedFrom     int64            `json:"scanned_from"`
	WindowTruncated bool             `json:"window_truncated"`
}

type TxReplayEvent struct {
	Kind          string   `json:"kind"`
	NodeID        int32    `json:"node_id"`
	ContractID    string   `json:"contract_id"`
	TemplateID    string   `json:"template_id,omitempty"`
	Choice        string   `json:"choice,omitempty"`
	ActingParties []string `json:"acting_parties,omitempty"`
	Consuming     bool     `json:"consuming,omitempty"`
	Signatories   []string `json:"signatories,omitempty"`
	Observers     []string `json:"observers,omitempty"`
}

type TxReplayResponse struct {
	SchemaVersion int             `json:"schema_version"`
	Instance      string          `json:"instance"`
	Parties       []string        `json:"parties,omitempty"`
	UpdateID      string          `json:"update_id"`
	Offset        int64           `json:"offset"`
	WorkflowID    string          `json:"workflow_id,omitempty"`
	EffectiveAt   string          `json:"effective_at,omitempty"`
	EventCount    int             `json:"event_count"`
	Events        []TxReplayEvent `json:"events"`
}
