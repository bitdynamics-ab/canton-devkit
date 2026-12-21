package config

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
)

func planReport(data []byte, instance string, dirs []string) types.LocalNetConfigPlanResponse {
	return localnetconfig.PlanReport(data, localnetconfig.PlanOptions{Instance: instance, Dirs: dirs, Project: localnetconfig.CurrentProject(), Baseline: localnetconfig.InstanceBaseline})
}
