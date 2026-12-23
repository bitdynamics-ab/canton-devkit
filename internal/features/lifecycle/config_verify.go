package lifecycle

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/verify"
)

const localnetCommand = "canton-devkit localnet "

var verifySettle = provision.RetryPolicy{Initial: 500 * time.Millisecond, Max: time.Second, Budget: 5 * time.Second, Call: 30 * time.Second}

func (c *instanceCheck) declaredProviders(req check.Request, run checkRun) ([]check.Provider, func()) {
	plan, err := localnetconfig.DeclaredPlan(c.state)
	if err != nil {
		return nil, func() {}
	}
	provisioned, err := localnetconfig.ProvisionedDARs(c.state)
	if err != nil {
		return nil, func() {}
	}
	clients := newProvisionClients(c.state)
	declared := verify.New(plan, clients, verify.Options{
		Instance:       c.name,
		StrictBalances: req.StrictBalances,
		StrictVetting:  req.StrictVetting,
		Provisioned:    provisioned,
		Needs:          []string{checkDocker, checkRecord},
		Wait:           run.wait,
		Settle:         run.settle,
	})
	return []check.Provider{check.ProviderFunc(func(ctx context.Context) ([]check.Check, error) {
		checks, err := declared.Checks(ctx)
		for i := range checks {
			checks[i].Run = c.repairDeclared(checks[i].ID, checks[i].Run)
		}
		return checks, err
	})}, func() { _ = clients.Close() }
}

func (c *instanceCheck) repairDeclared(id string, run func(context.Context) check.Outcome) func(context.Context) check.Outcome {
	return func(ctx context.Context) check.Outcome {
		out := run(ctx)
		named := slices.ContainsFunc(out.Remediation, func(step string) bool { return strings.HasPrefix(step, localnetCommand) })
		if out.Status != types.CheckFail || named {
			return out
		}
		steps := c.bringUp(ctx)
		if verify.RepairedByProvisioning(id, out) {
			steps = c.applyAgain(ctx)
		}
		return out.WithRemediation(c.repair(ctx, steps...)...)
	}
}

func VerifyConfig(ctx context.Context, name string, req check.Request) (types.CheckReport, error) {
	return verifyConfig(ctx, name, req, checkRun{busy: instanceBusy})
}

func verifyConfig(ctx context.Context, name string, req check.Request, run checkRun) (types.CheckReport, error) {
	s, err := registry.ReadWithDataDir(name)
	if err != nil {
		return types.CheckReport{}, err
	}
	if _, err := localnetconfig.DeclaredPlan(s); err != nil {
		return types.CheckReport{}, err
	}
	req.Only, req.Skip = []string{checkRecord, verify.Prefix + "*"}, nil
	run.settle = verifySettle
	report, err := runInstanceChecks(ctx, name, req, run)
	if err != nil {
		return report, err
	}
	if err := saveVerifyReport(s, report); err != nil {
		return report, fmt.Errorf("save the verify report: %w", err)
	}
	return report, nil
}

func saveVerifyReport(s *registry.State, report types.CheckReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.DataDir, localnetconfig.DirName, localnetconfig.VerifyFile)
	return replaceFileVia(path+"."+rand.Text()+".tmp", path, append(data, '\n'))
}

func (r *configRun) verifies(opts *UpOptions) bool {
	if r == nil || opts.SkipVerify {
		return false
	}
	return !opts.SkipProvision || !r.declaresItems()
}

func (o *StartOptions) refuseVerify(state *registry.State, readErr error) error {
	switch {
	case !o.Verify:
		return nil
	case o.SkipWait:
		return errors.New("--verify waits for the services to be ready; drop --no-wait")
	case errors.Is(readErr, registry.ErrNotFound):
		return fmt.Errorf("no instance named %q, so there is no LocalNet config to verify it against; create it with `localnet up %s --file <file>`", o.Name, o.Name)
	case readErr == nil && !localnetconfig.FromFile(state):
		return fmt.Errorf("%s: %w, so there is nothing to verify; drop --verify", o.Name, localnetconfig.ErrNotFromFile)
	}
	return nil
}

func (o *StartOptions) verify(ctx context.Context, prog progress.Progress) int {
	if !o.Verify {
		return exitcode.ExitSuccess
	}
	return verifyStep(ctx, prog, o.Name, check.Request{})
}

func verifyStep(ctx context.Context, prog progress.Progress, name string, req check.Request) int {
	prog.StartStep(progress.StepVerify, "")
	wait := provisionRetry
	wait.Budget = min(wait.Budget, time.Minute)
	report, err := verifyConfig(ctx, name, req, checkRun{busy: func(string) bool { return false }, wait: wait})
	switch {
	case ctx.Err() != nil:
		prog.FailStep(progress.StepVerify, "Interrupted while verifying the instance against its LocalNet config", nil)
		return exitcode.ExitTimeout
	case check.BadSelection(err):
		prog.FinishStep(progress.StepVerify, "nothing declared to verify")
		return exitcode.ExitSuccess
	case err != nil && report.SchemaVersion == 0:
		prog.FailStep(progress.StepVerify, "Verifying the instance against its LocalNet config failed", progress.WithCode(err, ErrCodeVerify))
		return exitcode.ExitRuntimeFailure
	case err != nil:
		prog.Warn(err.Error())
	}
	if !check.Failed(report, false) {
		met := 0
		for _, r := range report.Results {
			if strings.HasPrefix(r.ID, verify.Prefix) && r.Status != types.CheckSkip {
				met++
			}
		}
		summary := fmt.Sprintf("%d declared check%s met", met, pluralS(met))
		_, _ = fmt.Fprintf(prog.Out(), "Verified the LocalNet config: %s.\n", summary)
		prog.FinishStep(progress.StepVerify, summary)
		return exitcode.ExitSuccess
	}
	check.WriteTable(prog.Out(), report)
	var failed []string
	for _, r := range report.Results {
		if r.Status == types.CheckFail {
			failed = append(failed, r.ID)
		}
	}
	summary := "1 declared check is not met"
	if len(failed) != 1 {
		summary = fmt.Sprintf("%d declared checks are not met", len(failed))
	}
	cause := fmt.Errorf("%s; the instance is running, so fix the cause and run `%sconfig verify %s`", strings.Join(failed, ", "), localnetCommand, name)
	prog.FailStep(progress.StepVerify, summary, progress.WithCode(cause, ErrCodeVerify))
	return exitcode.ExitCheckFailed
}
