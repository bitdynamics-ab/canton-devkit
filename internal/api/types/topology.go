package types

type Topology struct {
	Profile            string            `json:"profile"`
	Participants       []string          `json:"participants"`
	DefaultParticipant string            `json:"default_participant"`
	Synchronizers      []SynchronizerRef `json:"synchronizers"`
	Fingerprint        string            `json:"fingerprint"`
}

type SynchronizerRef struct {
	Alias string `json:"alias"`
	ID    string `json:"id,omitempty"`
	Kind  string `json:"kind"`
}

type HostBinding struct {
	Mode string `json:"mode"`
	IP   string `json:"ip,omitempty"`
}

type TopologyValidateRequest struct {
	YAML          string `json:"yaml"`
	BaseDir       string `json:"base_dir,omitempty"`
	SpliceVersion string `json:"splice_version,omitempty"`
	Strict        bool   `json:"strict,omitempty"`
}

type TopologyIssue struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

type TopologyValidateResponse struct {
	SchemaVersion int             `json:"schema_version"`
	Valid         bool            `json:"valid"`
	Errors        int             `json:"errors"`
	Warnings      int             `json:"warnings"`
	Issues        []TopologyIssue `json:"issues"`
}

type TopologyBuiltin struct {
	Name string `json:"name"`
	YAML string `json:"yaml"`
}

type TopologyBuiltinsResponse struct {
	SchemaVersion int               `json:"schema_version"`
	Builtins      []TopologyBuiltin `json:"builtins"`
}
