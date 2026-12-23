package progress

import (
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

type Step string

const (
	StepResolveVersion Step = "resolve_version"
	StepAcquireLock    Step = "acquire_lock"
	StepPreflight      Step = "preflight"
	StepFetchSplice    Step = "fetch_splice"
	StepPersistState   Step = "persist_state"
	StepStartServices  Step = "start_services"
	StepWaitHealthy    Step = "wait_healthy"
	StepCaptureJWTs    Step = "capture_jwts"

	StepBootstrapSynchronizers Step = "bootstrap_synchronizers"
	StepLoadConfig             Step = "load_config"
	StepPlan                   Step = "plan"
	StepProvision              Step = "provision"
	StepVerify                 Step = "verify"
)

const (
	StepStopServices    Step = "stop_services"
	StepQuiesce         Step = "quiesce"
	StepDumpDatabase    Step = "dump_database"
	StepWriteArchive    Step = "write_archive"
	StepValidateArchive Step = "validate_archive"
	StepRestoreDatabase Step = "restore_database"
)

func DownSteps() []Step { return []Step{StepPreflight, StepStopServices} }

func SnapshotSteps() []Step {
	return []Step{StepPreflight, StepQuiesce, StepDumpDatabase, StepWriteArchive}
}

func RestoreSteps() []Step { return []Step{StepPreflight, StepValidateArchive, StepRestoreDatabase} }

func ApplySteps() []Step {
	return []Step{StepAcquireLock, StepLoadConfig, StepPlan, StepProvision, StepVerify}
}

func UpSteps() []Step {
	return []Step{
		StepLoadConfig,
		StepResolveVersion,
		StepAcquireLock,
		StepPlan,
		StepPreflight,
		StepFetchSplice,
		StepPersistState,
		StepStartServices,
		StepWaitHealthy,
		StepBootstrapSynchronizers,
		StepCaptureJWTs,
		StepProvision,
		StepVerify,
	}
}

type Progress interface {
	StartStep(step Step, detail string)
	UpdateStep(step Step, detail string, percent int)
	FinishStep(step Step, detail string)
	FailStep(step Step, summary string, cause error)
	Warn(message string)
	Done(detail string)
	Out() io.Writer
	Err() io.Writer
}

type TextProgress struct {
	OutW io.Writer
	ErrW io.Writer
	tty  bool
}

func NewTextProgress(out, errw io.Writer) *TextProgress {
	return &TextProgress{
		OutW: out,
		ErrW: errw,
		tty:  term.IsTerminal(out),
	}
}

var stepLabel = map[Step]string{
	StepResolveVersion: "Resolving version + adapter",
	StepAcquireLock:    "Acquiring instance lock",
	StepPreflight:      "Running preflight checks",
	StepFetchSplice:    "Fetching Splice LocalNet",
	StepPersistState:   "Persisting state + writing overlay",
	StepStartServices:  "Starting services",
	StepWaitHealthy:    "Waiting for services to become healthy",
	StepCaptureJWTs:    "Capturing JWTs · registering endpoints",

	StepBootstrapSynchronizers: "Bootstrapping dedicated synchronizers",
	StepLoadConfig:             "Loading the LocalNet config",
	StepPlan:                   "Planning the LocalNet",
	StepProvision:              "Provisioning parties, users, wallets and packages",
	StepVerify:                 "Verifying the instance against its LocalNet config",

	StepStopServices:    "Stopping services",
	StepQuiesce:         "Pausing writers",
	StepDumpDatabase:    "Dumping Postgres",
	StepWriteArchive:    "Writing archive",
	StepValidateArchive: "Validating archive",
	StepRestoreDatabase: "Restoring database",
}

var textVisibleSteps = map[Step]bool{
	StepPreflight:     true,
	StepStartServices: true,
	StepWaitHealthy:   true,

	StepBootstrapSynchronizers: true,
	StepProvision:              true,
	StepVerify:                 true,
}

func (t *TextProgress) StartStep(step Step, detail string) {
	if !textVisibleSteps[step] {
		return
	}
	label := labelFor(step)
	if !t.tty {
		if detail == "" {
			_, _ = fmt.Fprintf(t.OutW, "%s...\n", label)
			return
		}
		_, _ = fmt.Fprintf(t.OutW, "%s (%s)...\n", label, detail)
		return
	}
	body := term.Dimc("(running…)")
	_, _ = fmt.Fprintln(t.OutW)
	_, _ = fmt.Fprintln(t.OutW, term.Section(label, detail, body, 0))
}

func (t *TextProgress) UpdateStep(_ Step, _ string, _ int) {}

func (t *TextProgress) FinishStep(_ Step, _ string) {}

func (t *TextProgress) FailStep(_ Step, summary string, cause error) {
	if cause == nil {
		_, _ = fmt.Fprintln(t.ErrW, summary)
		return
	}
	_, _ = fmt.Fprintf(t.ErrW, "%s: %s\n", summary, cause)
}

func (t *TextProgress) Warn(message string) {
	_, _ = fmt.Fprintf(t.ErrW, "warning: %s\n", message)
}

func (t *TextProgress) Done(detail string) {
	if detail == "" {
		return
	}
	if !t.tty {
		_, _ = fmt.Fprintf(t.OutW, "\n%s\n\n", detail)
		return
	}
	body := term.Brandc("✦ ") + term.Textc(detail) + "\n" +
		term.Dimc("Run ") + term.Textc("dpm localnet env") +
		term.Dimc(" to export config, or ") + term.Textc("dpm localnet ui") +
		term.Dimc(" to open the dashboard.")
	_, _ = fmt.Fprintln(t.OutW)
	_, _ = fmt.Fprintln(t.OutW, term.Box(term.BoxBrand, body))
	_, _ = fmt.Fprintln(t.OutW)
}

func (t *TextProgress) Out() io.Writer { return t.OutW }

func (t *TextProgress) Err() io.Writer { return t.ErrW }

func StepLabel(step Step) string { return labelFor(step) }

func labelFor(step Step) string {
	if l, ok := stepLabel[step]; ok {
		return l
	}
	return string(step)
}

type NopProgress struct{}

func (NopProgress) StartStep(Step, string)       {}
func (NopProgress) UpdateStep(Step, string, int) {}
func (NopProgress) FinishStep(Step, string)      {}
func (NopProgress) FailStep(Step, string, error) {}
func (NopProgress) Warn(string)                  {}
func (NopProgress) Done(string)                  {}
func (NopProgress) Out() io.Writer               { return io.Discard }
func (NopProgress) Err() io.Writer               { return io.Discard }
