package splice

import (
	"cmp"
	"strings"
)

// Splice strictly validates the hint against
// `<organization>-<function>-<enumerator>` where organization +
// function are alphanumeric (underscores allowed, hyphens are the
// separator) and the enumerator is an integer.
func PartyHintFor(name string) string {
	return strings.ReplaceAll(name, "-", "_") + "-localparty-1"
}

type Adapter interface {
	MajorVersion() string
	ComposeFiles() []string
	EnvFiles() []string
	Profiles() []string
	OverlayEnv(p InstanceParams) map[string]string
	EndpointMap() map[string]int
	EndpointServices() map[string]ServicePort
	SupportsAlphaProtocol() bool
	CoreServices() []string
}

type InstanceParams struct {
	Name            string
	Identity        string
	Version         Version
	ProjectDir      string
	Ephemeral       bool
	UIPortOverrides map[string]int
	HostBindIP      string
}

func (p InstanceParams) PartyHint() string {
	return PartyHintFor(cmp.Or(p.Identity, p.Name))
}

type ServicePort struct {
	Service       string
	ContainerPort int
}
