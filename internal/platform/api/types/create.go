package types

type CreateInstanceRequest struct {
	Name              string   `json:"name"`
	Version           string   `json:"version,omitempty"`
	AllowUncurated    bool     `json:"allow_uncurated,omitempty"`
	Profiles          []string `json:"profiles,omitempty"`
	PortBase          int      `json:"port_base,omitempty"`
	ObservabilityMode string   `json:"observability_mode,omitempty"`
	ConfigYAML        string   `json:"config_yaml,omitempty"`
	ConfigBaseDir     string   `json:"config_base_dir,omitempty"`
	IgnoreRemote      bool     `json:"ignore_remote,omitempty"`
	SkipProvision     bool     `json:"skip_provision,omitempty"`
	SkipVerify        bool     `json:"skip_verify,omitempty"`
}

type ResumeInstanceRequest struct {
	SkipProvision bool `json:"skip_provision,omitempty"`
}

type CreateInstanceAccepted struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	EventsURL     string `json:"events_url"`
}
