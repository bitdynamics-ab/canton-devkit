package types

type PreflightReport struct {
	SchemaVersion int                `json:"schema_version"`
	OK            bool               `json:"ok"`
	Sections      []PreflightSection `json:"sections"`
	Summary       string             `json:"summary,omitempty"`
	ErrorCode     string             `json:"error_code,omitempty"`
}

type PreflightSection struct {
	Title  string           `json:"title"`
	Checks []PreflightCheck `json:"checks"`
}

type CheckName string

type PreflightCheck struct {
	Label       CheckName `json:"label"`
	Result      string    `json:"result"`
	Detail      string    `json:"detail,omitempty"`
	Elapsed     string    `json:"elapsed,omitempty"`
	Remediation []string  `json:"remediation,omitempty"`
}
