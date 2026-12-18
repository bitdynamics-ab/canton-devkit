package types

type ServiceStatus struct {
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Ports   string `json:"ports,omitempty"`
	CPUPct  string `json:"cpu_pct,omitempty"`
	Memory  string `json:"memory,omitempty"`
	Profile string `json:"profile,omitempty"`
}

const (
	ReachabilityOK          = "ok"
	ReachabilityUnreachable = "unreachable"
)

type Endpoint struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	URL    string `json:"url"`
	Port   int    `json:"port,omitempty"`
	Scheme string `json:"scheme,omitempty"`

	Reachability       string `json:"reachability,omitempty"`
	ReachabilityDetail string `json:"reachability_detail,omitempty"`
}

type Party struct {
	Wallet string `json:"wallet"`
	ID     string `json:"id"`
	Role   string `json:"role,omitempty"`
}

type Credential struct {
	Role        string `json:"role"`
	Participant string `json:"participant"`
	User        string `json:"user"`
	Audience    string `json:"audience"`
	JWT         string `json:"jwt"`
}
