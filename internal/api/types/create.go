package types

type CreateInstanceRequest struct {
	Name              string   `json:"name"`
	Version           string   `json:"version,omitempty"`
	AllowUncurated    bool     `json:"allow_uncurated,omitempty"`
	Profiles          []string `json:"profiles,omitempty"`
	PortBase          int      `json:"port_base,omitempty"`
	ObservabilityMode string   `json:"observability_mode,omitempty"`
	TopologyYAML      string   `json:"topology_yaml,omitempty"`
	TopologyBaseDir   string   `json:"topology_base_dir,omitempty"`
	SkipProvision     bool     `json:"skip_provision,omitempty"`
	SkipVerify        bool     `json:"skip_verify,omitempty"`
	IgnoreRemote      bool     `json:"ignore_remote,omitempty"`
}

type CreateInstanceAccepted struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	EventsURL     string `json:"events_url"`
}
