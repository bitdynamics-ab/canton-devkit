package v10

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	v06 "github.com/bitdynamics-ab/canton-devkit/internal/splice/v06"
)

type Adapter struct{ *v06.Adapter }

func New() *Adapter { return &Adapter{v06.New()} }

func (*Adapter) MajorVersion() string { return "0.10" }

func (*Adapter) SupportsMultiSync() bool { return true }

const ephemeralHostPort = "0:"

func (a *Adapter) OverlayEnv(p splice.InstanceParams) map[string]string {
	env := a.Adapter.OverlayEnv(p)
	if p.Ephemeral {
		env["TEST_PORT"] = ephemeralHostPort
	}
	if p.HostBindIP != "" {
		env["HOST_BIND_IP"] = p.HostBindIP
	}
	return env
}

var _ splice.Adapter = (*Adapter)(nil)
