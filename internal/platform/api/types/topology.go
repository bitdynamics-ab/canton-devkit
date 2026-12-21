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

type TopologyUpstreamRole struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

type TopologyNode struct {
	Name          string               `json:"name"`
	Kind          string               `json:"kind"`
	Origin        string               `json:"origin"`
	Slot          int                  `json:"slot,omitempty"`
	Synchronizers []TopologyConnection `json:"synchronizers"`
	Ports         TopologyNodePorts    `json:"ports"`
	HostPorts     TopologyNodePorts    `json:"host_ports"`
	Databases     []string             `json:"databases,omitempty"`
}

type TopologyNodePorts struct {
	Ledger         int `json:"ledger,omitempty"`
	Admin          int `json:"admin,omitempty"`
	JSON           int `json:"json,omitempty"`
	ValidatorAdmin int `json:"validator_admin,omitempty"`
	HTTPHealth     int `json:"http_health,omitempty"`
	GRPCHealth     int `json:"grpc_health,omitempty"`
}

type TopologyConnection struct {
	Synchronizer string `json:"synchronizer"`
	Priority     int    `json:"priority"`
}

type TopologySynchronizer struct {
	Name      string             `json:"name"`
	Alias     string             `json:"alias"`
	Origin    string             `json:"origin"`
	Slot      int                `json:"slot,omitempty"`
	Sequencer string             `json:"sequencer,omitempty"`
	Mediator  string             `json:"mediator,omitempty"`
	Databases []string           `json:"databases,omitempty"`
	Ports     *TopologySyncPorts `json:"ports,omitempty"`
	Members   []string           `json:"members"`
}

type TopologySyncPorts struct {
	MediatorAdmin   int `json:"mediator_admin"`
	SequencerPublic int `json:"sequencer_public"`
	SequencerAdmin  int `json:"sequencer_admin"`
	BFTPeer         int `json:"bft_peer"`
	SequencerHealth int `json:"sequencer_health"`
	MediatorHealth  int `json:"mediator_health"`
}
