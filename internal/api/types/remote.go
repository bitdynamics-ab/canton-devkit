package types

type TunnelForward struct {
	Key        string `json:"key"`
	Class      string `json:"class"`
	LocalPort  int    `json:"local_port"`
	RemotePort int    `json:"remote_port"`
	Required   bool   `json:"required"`
}

type TunnelPlanResponse struct {
	SchemaVersion int             `json:"schema_version"`
	Instance      string          `json:"instance"`
	Target        string          `json:"target,omitempty"`
	Forwards      []TunnelForward `json:"forwards"`
	Command       string          `json:"command"`
}
