package types

type Instance struct {
	SchemaVersion int    `json:"schema_version"`
	Name          string `json:"name"`
	SpliceVersion string `json:"splice_version"`
	Status        string `json:"status"`
	CreatedAt     string `json:"created_at"`
	Uptime        string `json:"uptime,omitempty"`

	ComposeProject  string `json:"compose_project"`
	DockerNetwork   string `json:"docker_network"`
	ContainerPrefix string `json:"container_prefix"`

	ProjectDir string `json:"project_dir"`
	DataDir    string `json:"data_dir"`

	Services        []ServiceStatus       `json:"services,omitempty"`
	LiveProbeFailed bool                  `json:"live_probe_failed,omitempty"`
	Endpoints       []Endpoint            `json:"endpoints,omitempty"`
	Parties         []Party               `json:"parties,omitempty"`
	Credentials     map[string]Credential `json:"credentials,omitempty"`

	Topology      *Topology    `json:"topology,omitempty"`
	HostBinding   *HostBinding `json:"host_binding,omitempty"`
	DevKitVersion string       `json:"devkit_version,omitempty"`
}

type InstanceSummary struct {
	Name          string `json:"name"`
	Status        string `json:"status"`
	SpliceVersion string `json:"splice_version"`
	Ports         string `json:"ports"`
	StartedAgo    string `json:"started_ago"`
	VolumeSize    string `json:"volume_size,omitempty"`
}

type ListResponse struct {
	SchemaVersion int               `json:"schema_version"`
	Instances     []InstanceSummary `json:"instances"`
	Warning       string            `json:"warning,omitempty"`
}
