package types

type ValidatorInfo struct {
	Name          string         `json:"name"`
	Kind          string         `json:"kind"`
	Builtin       bool           `json:"builtin"`
	Default       bool           `json:"default"`
	ParticipantID string         `json:"participant_id,omitempty"`
	Ports         map[string]int `json:"ports"`
	UIPortKey     string         `json:"ui_port_key,omitempty"`
	UIPort        int            `json:"ui_port,omitempty"`
	HasWalletUI   bool           `json:"has_wallet_ui"`
	HasANS        bool           `json:"has_ans"`
	Synchronizers []string       `json:"synchronizers,omitempty"`
}

type ValidatorsResponse struct {
	SchemaVersion    int             `json:"schema_version"`
	Instance         string          `json:"instance"`
	DefaultValidator string          `json:"default_validator"`
	Validators       []ValidatorInfo `json:"validators"`
}
