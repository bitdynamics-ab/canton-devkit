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

type TopologyPlanRequest struct {
	YAML     string `json:"yaml"`
	BaseDir  string `json:"base_dir,omitempty"`
	Instance string `json:"instance,omitempty"`
}

type TopologyPlanResponse struct {
	SchemaVersion int              `json:"schema_version"`
	Valid         bool             `json:"valid"`
	Issues        []TopologyIssue  `json:"issues"`
	Plan          *TopologyPlan    `json:"plan,omitempty"`
	Changes       *TopologyChanges `json:"changes,omitempty"`
}

type TopologyPlan struct {
	Instance           string                 `json:"instance,omitempty"`
	SpliceVersion      string                 `json:"splice_version"`
	BasePort           int                    `json:"base_port,omitempty"`
	Digest             string                 `json:"digest"`
	UpstreamRoles      []TopologyUpstreamRole `json:"upstream_roles"`
	UpstreamEquivalent bool                   `json:"upstream_equivalent"`
	Nodes              []TopologyNode         `json:"nodes"`
	Synchronizers      []TopologySynchronizer `json:"synchronizers"`
	Parties            []TopologyPartyPlan    `json:"parties"`
	Users              []TopologyUserPlan     `json:"users"`
	Packages           []TopologyPackagePlan  `json:"packages"`
	Vetting            []TopologyVetCell      `json:"vetting"`
	Databases          []string               `json:"databases"`
	Memory             TopologyMemory         `json:"memory"`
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

type TopologyPartyPlan struct {
	Node          string   `json:"node"`
	Hint          string   `json:"hint"`
	Amulets       string   `json:"amulets,omitempty"`
	Synchronizers []string `json:"synchronizers"`
}

type TopologyUserPlan struct {
	Node         string                  `json:"node"`
	ID           string                  `json:"id"`
	PrimaryParty string                  `json:"primary_party,omitempty"`
	Rights       []string                `json:"rights"`
	Parties      []TopologyUserPartyPlan `json:"parties"`
}

type TopologyUserPartyPlan struct {
	Hint   string   `json:"hint"`
	Rights []string `json:"rights"`
}

type TopologyPackagePlan struct {
	Name     string        `json:"name"`
	Source   string        `json:"source"`
	Path     string        `json:"path"`
	DARs     []TopologyDAR `json:"dars"`
	UploadTo []string      `json:"upload_to"`
}

type TopologyDAR struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
}

type TopologyVetCell struct {
	Package      string `json:"package"`
	Node         string `json:"node"`
	Synchronizer string `json:"synchronizer"`
}

type TopologyMemory struct {
	MinBytes               uint64 `json:"min_bytes"`
	RecommendedBytes       uint64 `json:"recommended_bytes"`
	BaseMinBytes           uint64 `json:"base_min_bytes"`
	BaseRecommendedBytes   uint64 `json:"base_recommended_bytes"`
	GeneratedValidators    int    `json:"generated_validators"`
	DedicatedSynchronizers int    `json:"dedicated_synchronizers"`
	UpstreamRolesOff       int    `json:"upstream_roles_off"`
}

type TopologyChanges struct {
	Instance string           `json:"instance"`
	Basis    string           `json:"basis"`
	Class    string           `json:"class"`
	Items    []TopologyChange `json:"items"`
}

type TopologyChange struct {
	Class  string `json:"class"`
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Reason string `json:"reason"`
}

type TopologyStatusResponse struct {
	SchemaVersion int           `json:"schema_version"`
	Instance      string        `json:"instance"`
	Status        string        `json:"status"`
	Source        string        `json:"source,omitempty"`
	Plan          *TopologyPlan `json:"plan"`
	LastVerify    *CheckReport  `json:"last_verify,omitempty"`
}

type TopologyApplyRequest struct {
	YAML         string `json:"yaml,omitempty"`
	BaseDir      string `json:"base_dir,omitempty"`
	Phase        string `json:"phase,omitempty"`
	ApplyRestart bool   `json:"apply_restart,omitempty"`
	Recreate     bool   `json:"recreate,omitempty"`
}

type TopologyExportResponse struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	Basis         string `json:"basis"`
	YAML          string `json:"yaml"`
}

type TopologyVerifyRequest struct {
	StrictBalances bool `json:"strict_balances,omitempty"`
	StrictVetting  bool `json:"strict_vetting,omitempty"`
}
