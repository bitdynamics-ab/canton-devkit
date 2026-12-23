package types

type LocalNetConfigValidateRequest struct {
	YAML          string `json:"yaml"`
	BaseDir       string `json:"base_dir,omitempty"`
	SpliceVersion string `json:"splice_version,omitempty"`
	Strict        bool   `json:"strict,omitempty"`
}

type LocalNetConfigIssue struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

type LocalNetConfigValidateResponse struct {
	SchemaVersion int                   `json:"schema_version"`
	Valid         bool                  `json:"valid"`
	Errors        int                   `json:"errors"`
	Warnings      int                   `json:"warnings"`
	Issues        []LocalNetConfigIssue `json:"issues"`
}

type LocalNetConfigBuiltin struct {
	Name string `json:"name"`
	YAML string `json:"yaml"`
}

type LocalNetConfigBuiltinsResponse struct {
	SchemaVersion int                     `json:"schema_version"`
	Builtins      []LocalNetConfigBuiltin `json:"builtins"`
}

type LocalNetConfigPlanRequest struct {
	YAML     string `json:"yaml"`
	BaseDir  string `json:"base_dir,omitempty"`
	Instance string `json:"instance,omitempty"`
}

type LocalNetConfigPlanResponse struct {
	SchemaVersion int                    `json:"schema_version"`
	Valid         bool                   `json:"valid"`
	Issues        []LocalNetConfigIssue  `json:"issues"`
	Plan          *LocalNetConfigPlan    `json:"plan,omitempty"`
	Changes       *LocalNetConfigChanges `json:"changes,omitempty"`
}

type LocalNetConfigPlan struct {
	Instance           string                       `json:"instance,omitempty"`
	SpliceVersion      string                       `json:"splice_version"`
	BasePort           int                          `json:"base_port,omitempty"`
	Digest             string                       `json:"digest"`
	UpstreamRoles      []LocalNetConfigUpstreamRole `json:"upstream_roles"`
	UpstreamEquivalent bool                         `json:"upstream_equivalent"`
	Nodes              []LocalNetConfigNode         `json:"nodes"`
	Synchronizers      []LocalNetConfigSynchronizer `json:"synchronizers"`
	Parties            []LocalNetConfigPartyPlan    `json:"parties"`
	Users              []LocalNetConfigUserPlan     `json:"users"`
	Packages           []LocalNetConfigPackagePlan  `json:"packages"`
	Vetting            []LocalNetConfigVetCell      `json:"vetting"`
	Databases          []string                     `json:"databases"`
	Memory             LocalNetConfigMemory         `json:"memory"`
}

type LocalNetConfigPartyPlan struct {
	Node          string   `json:"node"`
	Hint          string   `json:"hint"`
	Amulets       string   `json:"amulets,omitempty"`
	Synchronizers []string `json:"synchronizers"`
}

type LocalNetConfigUserPlan struct {
	Node         string                        `json:"node"`
	ID           string                        `json:"id"`
	PrimaryParty string                        `json:"primary_party,omitempty"`
	Rights       []string                      `json:"rights"`
	Parties      []LocalNetConfigUserPartyPlan `json:"parties"`
}

type LocalNetConfigUserPartyPlan struct {
	Hint   string   `json:"hint"`
	Rights []string `json:"rights"`
}

type LocalNetConfigPackagePlan struct {
	Name     string              `json:"name"`
	Source   string              `json:"source"`
	Path     string              `json:"path"`
	DARs     []LocalNetConfigDAR `json:"dars"`
	UploadTo []string            `json:"upload_to"`
}

type LocalNetConfigDAR struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
}

type LocalNetConfigVetCell struct {
	Package      string `json:"package"`
	Node         string `json:"node"`
	Synchronizer string `json:"synchronizer"`
}

type LocalNetConfigMemory struct {
	MinBytes               uint64 `json:"min_bytes"`
	RecommendedBytes       uint64 `json:"recommended_bytes"`
	BaseMinBytes           uint64 `json:"base_min_bytes"`
	BaseRecommendedBytes   uint64 `json:"base_recommended_bytes"`
	GeneratedValidators    int    `json:"generated_validators"`
	DedicatedSynchronizers int    `json:"dedicated_synchronizers"`
	UpstreamRolesOff       int    `json:"upstream_roles_off"`
}

type LocalNetConfigChanges struct {
	Instance string                 `json:"instance"`
	Basis    string                 `json:"basis"`
	Class    string                 `json:"class"`
	Items    []LocalNetConfigChange `json:"items"`
}

type LocalNetConfigChange struct {
	Class  string `json:"class"`
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Reason string `json:"reason"`
}

type LocalNetConfigUpstreamRole struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

type LocalNetConfigNode struct {
	Name          string                     `json:"name"`
	Kind          string                     `json:"kind"`
	Origin        string                     `json:"origin"`
	Slot          int                        `json:"slot,omitempty"`
	Synchronizers []LocalNetConfigConnection `json:"synchronizers"`
	Ports         LocalNetConfigNodePorts    `json:"ports"`
	HostPorts     LocalNetConfigNodePorts    `json:"host_ports"`
	Databases     []string                   `json:"databases,omitempty"`
}

type LocalNetConfigNodePorts struct {
	Ledger         int `json:"ledger,omitempty"`
	Admin          int `json:"admin,omitempty"`
	JSON           int `json:"json,omitempty"`
	ValidatorAdmin int `json:"validator_admin,omitempty"`
	HTTPHealth     int `json:"http_health,omitempty"`
	GRPCHealth     int `json:"grpc_health,omitempty"`
}

type LocalNetConfigConnection struct {
	Synchronizer string `json:"synchronizer"`
	Priority     int    `json:"priority"`
}

type LocalNetConfigSynchronizer struct {
	Name      string                   `json:"name"`
	Alias     string                   `json:"alias"`
	Origin    string                   `json:"origin"`
	Slot      int                      `json:"slot,omitempty"`
	Sequencer string                   `json:"sequencer,omitempty"`
	Mediator  string                   `json:"mediator,omitempty"`
	Databases []string                 `json:"databases,omitempty"`
	Ports     *LocalNetConfigSyncPorts `json:"ports,omitempty"`
	Members   []string                 `json:"members"`
}

type LocalNetConfigSyncPorts struct {
	MediatorAdmin   int `json:"mediator_admin"`
	SequencerPublic int `json:"sequencer_public"`
	SequencerAdmin  int `json:"sequencer_admin"`
	BFTPeer         int `json:"bft_peer"`
	SequencerHealth int `json:"sequencer_health"`
	MediatorHealth  int `json:"mediator_health"`
}

type LocalNetConfigStatusResponse struct {
	SchemaVersion int                 `json:"schema_version"`
	Instance      string              `json:"instance"`
	Status        string              `json:"status"`
	Source        string              `json:"source,omitempty"`
	Plan          *LocalNetConfigPlan `json:"plan"`
	LastVerify    *CheckReport        `json:"last_verify,omitempty"`
}

type LocalNetConfigVerifyRequest struct {
	StrictBalances bool `json:"strict_balances,omitempty"`
	StrictVetting  bool `json:"strict_vetting,omitempty"`
}

type LocalNetConfigExportResponse struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	Basis         string `json:"basis"`
	YAML          string `json:"yaml"`
}

type LocalNetConfigApplyRequest struct {
	YAML         string `json:"yaml,omitempty"`
	BaseDir      string `json:"base_dir,omitempty"`
	Phase        string `json:"phase,omitempty"`
	ApplyRestart bool   `json:"apply_restart,omitempty"`
	Recreate     bool   `json:"recreate,omitempty"`
}
