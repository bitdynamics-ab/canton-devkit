package lifecycle

import (
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
)

type containerObs struct {
	Service string
	State   string
	Health  string
	Status  string
	LogTail string
}

func diagnoseFromObs(c containerObs) string {
	if c.Health != "unhealthy" && c.State != "restarting" && c.State != "exited" {
		return ""
	}
	if isRestartingOOM(c.Status) {
		if strings.Contains(c.LogTail, "exceeds half of the container's total memory") {
			return progress.ErrCodeCantonOOM
		}
		if c.Service == "canton" {
			return progress.ErrCodeCantonOOM
		}
	}
	return ""
}

func isRestartingOOM(status string) bool {
	return strings.Contains(status, "Restarting (137)") ||
		strings.Contains(status, "Restarting (143)")
}
