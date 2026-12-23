package check

import (
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

func RecordFailures(r types.CheckReport) {
	for _, res := range r.Results {
		if res.Status == types.CheckFail {
			telemetry.Inc("dpm/check_fail", telemetryID(res.ID))
		}
	}
}

func telemetryID(id string) string {
	parts := strings.Split(id, ".")
	switch {
	case len(parts) <= 2:
		return id
	case parts[0] == "participant" || parts[0] == "validator":
		return parts[0] + "." + parts[len(parts)-1]
	}
	return parts[0] + "." + parts[1]
}
