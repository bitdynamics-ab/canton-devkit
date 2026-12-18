package topology

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	topo "github.com/bitdynamics-ab/canton-devkit/internal/platform/topology"
)

func planReport(data []byte, instance string, dirs []string) types.TopologyPlanResponse {
	return topo.PlanReport(data, topo.PlanOptions{Instance: instance, Dirs: dirs, Project: topo.CurrentProject(), Baseline: topo.InstanceBaseline})
}
