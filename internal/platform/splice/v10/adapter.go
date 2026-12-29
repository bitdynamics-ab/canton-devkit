package v10

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	v09 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v09"
)

type Adapter struct{ *v09.Adapter }

func New() *Adapter { return &Adapter{v09.New()} }

func (*Adapter) MajorVersion() string { return "0.10" }

func (a *Adapter) OverlayEnv(p splice.InstanceParams) map[string]string {
	env := a.Adapter.OverlayEnv(p)
	if p.Ephemeral {
		env["TEST_PORT"] = "0:"
	}
	if p.HostBindIP != "" {
		env["HOST_BIND_IP"] = p.HostBindIP
	}
	return env
}

var _ splice.Adapter = (*Adapter)(nil)
