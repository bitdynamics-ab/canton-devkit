package types

type Topology struct {
	Profile            string            `json:"profile"`
	Participants       []string          `json:"participants"`
	DefaultParticipant string            `json:"default_participant"`
	Synchronizers      []SynchronizerRef `json:"synchronizers"`
	Fingerprint        string            `json:"fingerprint"`
	Source             string            `json:"source,omitempty"`
	Digest             string            `json:"digest,omitempty"`
}

type SynchronizerRef struct {
	Alias string `json:"alias"`
	ID    string `json:"id,omitempty"`
	Kind  string `json:"kind"`
}

type TopologyParticipant struct {
	Name          string `json:"name"`
	ParticipantID string `json:"participant_id,omitempty"`
}

type HostBinding struct {
	Mode string `json:"mode"`
	IP   string `json:"ip,omitempty"`
}
