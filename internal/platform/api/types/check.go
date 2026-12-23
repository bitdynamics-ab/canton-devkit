package types

type CheckStatus string

const (
	CheckPass CheckStatus = "pass"
	CheckFail CheckStatus = "fail"
	CheckWarn CheckStatus = "warn"
	CheckSkip CheckStatus = "skip"
)

const (
	CheckHealthy   = "healthy"
	CheckDegraded  = "degraded"
	CheckUnhealthy = "unhealthy"
)

type CheckTarget struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type CheckSummary struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Warned  int `json:"warned"`
	Skipped int `json:"skipped"`
}

type CheckResult struct {
	ID          string            `json:"id"`
	Suite       string            `json:"suite"`
	Name        string            `json:"name"`
	Status      CheckStatus       `json:"status"`
	DurationMS  int64             `json:"duration_ms"`
	Message     string            `json:"message"`
	Detail      string            `json:"detail,omitempty"`
	Remediation []string          `json:"remediation,omitempty"`
	Evidence    map[string]string `json:"evidence,omitempty"`
}

type CheckReport struct {
	SchemaVersion int           `json:"schema_version"`
	Target        CheckTarget   `json:"target"`
	DevKitVersion string        `json:"devkit_version"`
	SpliceVersion string        `json:"splice_version"`
	Fingerprint   string        `json:"fingerprint,omitempty"`
	StartedAt     string        `json:"started_at"`
	DurationMS    int64         `json:"duration_ms"`
	Overall       string        `json:"overall"`
	Summary       CheckSummary  `json:"summary"`
	Results       []CheckResult `json:"results"`
}
