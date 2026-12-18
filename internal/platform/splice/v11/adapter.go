package v11

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	v10 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v10"
)

type Adapter struct{ *v10.Adapter }

func New() *Adapter { return &Adapter{v10.New()} }

func (*Adapter) MajorVersion() string { return "0.11" }

var _ splice.Adapter = (*Adapter)(nil)
