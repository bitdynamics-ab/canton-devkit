package snapshot

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"

var (
	stepQuiesce         = progress.Step{Name: "quiesce", Label: "Pausing writers"}
	stepDumpDatabase    = progress.Step{Name: "dump_database", Label: "Dumping Postgres"}
	stepWriteArchive    = progress.Step{Name: "write_archive", Label: "Writing archive"}
	stepValidateArchive = progress.Step{Name: "validate_archive", Label: "Validating archive"}
	stepRestoreDatabase = progress.Step{Name: "restore_database", Label: "Restoring database"}
)

var snapshotOperation = progress.Operation{Name: "snapshot", Steps: []progress.Step{
	progress.StepPreflight,
	stepQuiesce,
	stepDumpDatabase,
	stepWriteArchive,
}}

var restoreOperation = progress.Operation{Name: "restore", Steps: []progress.Step{
	progress.StepPreflight,
	stepValidateArchive,
	stepRestoreDatabase,
}}
