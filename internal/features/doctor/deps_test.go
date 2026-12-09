package doctor

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
)

func stubDeps() Deps {
	return Deps{
		UIReachabilityCheck: func(context.Context) docker.CheckResult {
			return docker.CheckResult{
				Name:   "UI ports reachability (running instances)",
				Status: docker.StatusSkipped,
				Detail: "no running LocalNet instances",
			}
		},
	}
}
