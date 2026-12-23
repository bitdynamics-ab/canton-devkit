package lifecycle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type provisionClients interface {
	provision.Clients
	Close() error
}

var newProvisionClients = func(state *registry.State) provisionClients {
	return provision.NewStateClients(state)
}

var provisionRetry = provision.DefaultRetry

func (r *configRun) declaresItems() bool {
	return r != nil && provision.Declares(r.plan)
}

func (r *configRun) provisions(opts *UpOptions) bool {
	return r.declaresItems() && !opts.SkipProvision
}

func (r *configRun) provisionStep(ctx context.Context, prog progress.Progress, state *registry.State) int {
	prog.StartStep(progress.StepProvision, "")
	report, err := r.provision(ctx, prog, state, "")
	if err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(progress.StepProvision, "Interrupted while provisioning the LocalNet config", nil)
			return exitcode.ExitTimeout
		}
		prog.FailStep(progress.StepProvision, "Provisioning the LocalNet config failed",
			progress.WithCode(fmt.Errorf("%w; the services are up, so fix this and run up again, with --file if you change the file, to create what is missing", err), ErrCodeProvision))
		return exitcode.ExitRuntimeFailure
	}
	r.recordPackages(report)
	if err := r.markRunning(state); err != nil {
		return failSavedPlan(prog, progress.StepProvision, state, err)
	}
	prog.FinishStep(progress.StepProvision, report.Summary())
	_, _ = fmt.Fprintf(prog.Out(), "Provisioned the LocalNet config: %s. Report: %s\n", report.Summary(), r.reportPath())
	return exitcode.ExitSuccess
}

func (r *configRun) recordPackages(report *provision.Report) {
	r.provisioned, r.dars = nil, darsOf(r.dars, r.keep)
	maps.Copy(r.dars, report.DARs)
	for _, p := range r.plan.Packages {
		r.provisioned = append(r.provisioned, p.Name)
	}
}

func (r *configRun) provision(ctx context.Context, prog progress.Progress, state *registry.State, only provision.Phase) (*provision.Report, error) {
	runID := provisionRunID(r.reportPath())
	if err := writeProvisionReport(r.reportPath(), &provision.Report{Instance: state.Name, RunID: runID, Phases: []provision.PhaseReport{}}); err != nil {
		return nil, fmt.Errorf("record the provisioning run: %w", err)
	}
	clients := newProvisionClients(state)
	defer func() { _ = clients.Close() }()
	report, err := provision.Provision(ctx, r.plan, clients, provision.Options{
		Instance: state.Name,
		RunID:    runID,
		Retry:    provisionRetry,
		Keep:     r.keep,
		Only:     only,
		Update:   func(detail string, pct int) { prog.UpdateStep(progress.StepProvision, detail, pct) },
	})
	if werr := writeProvisionReport(r.reportPath(), report); werr != nil {
		prog.Warn(fmt.Sprintf("could not save the provisioning report: %s", werr))
	}
	return report, err
}

func (r *configRun) reportPath() string {
	return filepath.Join(r.output.Dir, localnetconfig.ProvisionFile)
}

func writeProvisionReport(path string, report *provision.Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(path, append(data, '\n'))
}

func provisionRunID(path string) string {
	data, err := os.ReadFile(path)
	if err == nil {
		var last provision.Report
		if json.Unmarshal(data, &last) == nil && last.RunID != "" && last.FinishedAt == "" {
			return last.RunID
		}
	}
	return newRunID()
}

func newRunID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
