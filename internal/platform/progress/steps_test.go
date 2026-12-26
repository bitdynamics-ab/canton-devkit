package progress

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"

const (
	opBuild types.Operation = "build"
	opSave  types.Operation = "save"
)

var (
	stepQuiet = Step{Name: "quiet_step", Label: "Working quietly"}
	stepShown = Step{Name: "shown_step", Label: "Working in the open", ShownInText: true}
	stepDump  = Step{Name: "dump_step", Label: "Dumping data"}
)
