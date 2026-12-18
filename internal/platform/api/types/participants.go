package types

type ParticipantInfo struct {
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

type ParticipantsResponse struct {
	SchemaVersion      int               `json:"schema_version"`
	Instance           string            `json:"instance"`
	DefaultParticipant string            `json:"default_participant"`
	Participants       []ParticipantInfo `json:"participants"`
}
