package localnetconfig

type File struct {
	Version                FileVersion            `yaml:"version" required:"true"`
	Name                   string                 `yaml:"name"`
	SpliceVersion          string                 `yaml:"spliceVersion" alias:"splice"`
	BasePort               int                    `yaml:"basePort"`
	Auth                   *Auth                  `yaml:"auth"`
	DedicatedSynchronizers DedicatedSynchronizers `yaml:"dedicatedSynchronizers" alias:"dedicated-synchronizers"`
	SV                     *SVConfig              `yaml:"sv"`
	Validators             Validators             `yaml:"validators"`
	Packages               Packages               `yaml:"packages"`
	Remote                 *Remote                `yaml:"remote"`

	positions map[string]Position
}

type FileVersion int

type DedicatedSynchronizers []DedicatedSynchronizer

type DedicatedSynchronizer struct {
	Name  string `yaml:"-"`
	Alias string `yaml:"alias"`
}

type SVConfig struct {
	Synchronizers []Connection `yaml:"synchronizers"`
}

type Validators struct {
	Count int
	List  []Validator
	count bool
}

type Validator struct {
	Name          string       `yaml:"name" required:"true"`
	Synchronizers []Connection `yaml:"synchronizers"`
	Parties       []Party      `yaml:"parties"`
	Users         []User       `yaml:"users"`
}

type Connection struct {
	Name     string `yaml:"name" required:"true"`
	Priority *int   `yaml:"priority"`
}

type Party struct {
	Hint        string  `yaml:"hint" required:"true"`
	DisplayName string  `yaml:"displayName"`
	Amulets     Decimal `yaml:"amulets"`
}

type Decimal string

type User struct {
	ID           string      `yaml:"id" required:"true"`
	PrimaryParty string      `yaml:"primaryParty"`
	Rights       []Right     `yaml:"rights"`
	Parties      []UserParty `yaml:"parties"`
}

type UserParty struct {
	Hint   string       `yaml:"hint" required:"true"`
	Rights []PartyRight `yaml:"rights"`
}

type Right string

const (
	RightParticipantAdmin      Right = "ParticipantAdmin"
	RightCanActAs              Right = "CanActAs"
	RightCanReadAs             Right = "CanReadAs"
	RightCanExecuteAs          Right = "CanExecuteAs"
	RightCanReadAsAnyParty     Right = "CanReadAsAnyParty"
	RightCanExecuteAsAnyParty  Right = "CanExecuteAsAnyParty"
	RightCanActAsAnyParty      Right = "CanActAsAnyParty"
	RightIdentityProviderAdmin Right = "IdentityProviderAdmin"
)

var Rights = []Right{
	RightParticipantAdmin,
	RightCanActAs,
	RightCanReadAs,
	RightCanExecuteAs,
	RightCanReadAsAnyParty,
	RightCanExecuteAsAnyParty,
	RightCanActAsAnyParty,
	RightIdentityProviderAdmin,
}

type PartyRight string

const (
	PartyRightCanActAs     PartyRight = "CanActAs"
	PartyRightCanReadAs    PartyRight = "CanReadAs"
	PartyRightCanExecuteAs PartyRight = "CanExecuteAs"
)

var PartyRights = []PartyRight{PartyRightCanActAs, PartyRightCanReadAs, PartyRightCanExecuteAs}

type Packages struct {
	List    []Package
	Project bool
	set     bool
}

type Package struct {
	Name     string              `yaml:"name"`
	DAR      string              `yaml:"dar"`
	Project  string              `yaml:"project"`
	UploadTo []string            `yaml:"uploadTo"`
	Vet      map[string][]string `yaml:"vet"`
}

type Auth struct {
	Mode     string        `yaml:"mode"`
	Keycloak *KeycloakAuth `yaml:"keycloak"`
}

type KeycloakAuth struct {
	Admin    string `yaml:"admin"`
	Password string `yaml:"password"`
}

type Remote struct {
	Host         string `yaml:"host" required:"true"`
	User         string `yaml:"user" required:"true"`
	IdentityFile string `yaml:"identityFile"`
	Port         int    `yaml:"port"`
}

const (
	GlobalSynchronizer = "global"
	AppSynchronizer    = "app-synchronizer"
	SVName             = "sv"
	AppProvider        = "app-provider"
	AppUser            = "app-user"
	AuthUnsafeHS256    = "unsafe-hs256"
)
