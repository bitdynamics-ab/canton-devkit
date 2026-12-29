package lifecycle

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"

var (
	stepResolveVersion = progress.Step{Name: "resolve_version", Label: "Resolving version + adapter"}
	stepAcquireLock    = progress.Step{Name: "acquire_lock", Label: "Acquiring instance lock"}
	stepFetchSplice    = progress.Step{Name: "fetch_splice", Label: "Fetching Splice LocalNet"}
	stepPersistState   = progress.Step{Name: "persist_state", Label: "Persisting state + writing overlay"}
	stepStartServices  = progress.Step{Name: "start_services", Label: "Starting services", ShownInText: true}
	stepWaitHealthy    = progress.Step{Name: "wait_healthy", Label: "Waiting for services to become healthy", ShownInText: true}
	stepCaptureJWTs    = progress.Step{Name: "capture_jwts", Label: "Capturing JWTs · registering endpoints"}
	stepBuildPackages  = progress.Step{Name: "build_packages", Label: "Building the packages of the LocalNet config", ShownInText: true}
	stepApplyConfig    = progress.Step{Name: "apply_config", Label: "Creating parties, balances and packages", ShownInText: true}
	stepVerifyConfig   = progress.Step{Name: "verify_config", Label: "Checking the LocalNet against its config", ShownInText: true}
	stepStopServices   = progress.Step{Name: "stop_services", Label: "Stopping services"}
)

var upOperation = progress.Operation{Name: "up", Steps: []progress.Step{
	stepResolveVersion,
	stepAcquireLock,
	progress.StepPreflight,
	stepBuildPackages,
	stepFetchSplice,
	stepPersistState,
	stepStartServices,
	stepWaitHealthy,
	stepCaptureJWTs,
	stepApplyConfig,
	stepVerifyConfig,
}}

var downOperation = progress.Operation{Name: "down", Steps: []progress.Step{progress.StepPreflight, stepStopServices}}
