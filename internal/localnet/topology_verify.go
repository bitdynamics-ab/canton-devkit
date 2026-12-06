package localnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/verify"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

const TopologyVerifyFile = "verify.json"

var ErrNoTopology = errors.New("the instance was not created from a topology file")

type TopologyVerifyOptions struct {
	Name           string
	Format         string
	StrictBalances bool
	StrictVetting  bool
}

func declaredProviders(s *registry.State, req CheckRequest) ([]check.Provider, func(), error) {
	noop := func() {}
	if s == nil || s.Topology == nil || s.Topology.Digest == "" {
		return nil, noop, nil
	}
	plan, err := readSavedPlan(s.Name)
	if err != nil {
		return nil, noop, fmt.Errorf("read the saved topology plan: %w", err)
	}
	if plan == nil {
		return nil, noop, nil
	}
	clients := newProvisionClients(s)
	p := verify.New(plan, clients, verify.Options{
		Instance:       s.Name,
		StrictBalances: req.StrictBalances,
		StrictVetting:  req.StrictVetting,
		Needs:          []string{"registry.state"},
	})
	return []check.Provider{p}, func() { _ = clients.Close() }, nil
}

func VerifyTopology(ctx context.Context, name string, req CheckRequest) (types.CheckReport, error) {
	s, err := registry.Read(name)
	if err != nil {
		return types.CheckReport{}, err
	}
	if s.Topology == nil || s.Topology.Digest == "" {
		return types.CheckReport{}, ErrNoTopology
	}
	req.Only = []string{"registry.state", verify.Prefix + "*"}
	report, err := CollectCheck(ctx, name, req)
	if err != nil {
		return report, err
	}
	if werr := writeVerifyReport(topologyDir(name), report); werr != nil {
		return report, fmt.Errorf("save the verify report: %w", werr)
	}
	return report, nil
}

func writeVerifyReport(dir string, report types.CheckReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, TopologyVerifyFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func LastVerifyReport(name string) (*types.CheckReport, error) {
	data, err := os.ReadFile(filepath.Join(topologyDir(name), TopologyVerifyFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r types.CheckReport
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("read %s: %w", TopologyVerifyFile, err)
	}
	return &r, nil
}

func RunTopologyVerify(ctx context.Context, out, errw io.Writer, opts TopologyVerifyOptions) int {
	name, err := resolveInstanceName(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return ExitUserError
	}
	report, err := VerifyTopology(ctx, name, CheckRequest{StrictBalances: opts.StrictBalances, StrictVetting: opts.StrictVetting})
	var unknown *check.UnknownSelectorError
	switch {
	case errors.Is(err, registry.ErrNotFound):
		_, _ = fmt.Fprintf(errw, "instance %q not registered\n", name)
		return ExitUserError
	case errors.Is(err, ErrNoTopology):
		_, _ = fmt.Fprintf(errw, "%s: %s; create it with `canton-devkit localnet up %s -f <file>`\n", name, err, name)
		return ExitUserError
	case errors.As(err, &unknown):
		_, _ = fmt.Fprintf(errw, "%s: the saved topology plan declares nothing to verify\n", name)
		return ExitUserError
	case err != nil && report.SchemaVersion == 0:
		_, _ = fmt.Fprintln(errw, err)
		return ExitRuntimeFailure
	case err != nil:
		_, _ = fmt.Fprintf(errw, "Warning: %s\n", err)
	}
	if werr := check.Write(out, opts.Format, report); werr != nil {
		_, _ = fmt.Fprintln(errw, werr)
		return ExitRuntimeFailure
	}
	recordCheckFailures(report)
	if check.Failed(report, false) {
		return ExitCheckFailed
	}
	return ExitSuccess
}

func verifyAfterUp(ctx context.Context, prog Progress, name string) int {
	prog.StartStep(StepVerify, "")
	report, err := VerifyTopology(ctx, name, CheckRequest{StrictBalances: true})
	var unknown *check.UnknownSelectorError
	switch {
	case errors.As(err, &unknown):
		prog.FinishStep(StepVerify, "nothing declared to verify")
		return ExitSuccess
	case err != nil && report.SchemaVersion == 0:
		if ctx.Err() != nil {
			prog.FailStep(StepVerify, "Interrupted while verifying the topology", nil)
			return ExitTimeout
		}
		prog.FailStep(StepVerify, "Verifying the topology failed", WithCode(err, ErrCodeVerify))
		return ExitRuntimeFailure
	case err != nil:
		prog.Warn(err.Error())
	}
	if !check.Failed(report, false) {
		met := 0
		for _, r := range report.Results {
			if strings.HasPrefix(r.ID, verify.Prefix) && r.Status != types.CheckFail && r.Status != types.CheckSkip {
				met++
			}
		}
		prog.FinishStep(StepVerify, fmt.Sprintf("%d declared %s met", met, plural(met, "check", "checks")))
		return ExitSuccess
	}
	check.WriteTable(prog.Out(), report)
	var failed []string
	for _, r := range report.Results {
		if r.Status == types.CheckFail {
			failed = append(failed, r.ID)
		}
	}
	cause := fmt.Errorf("%s; the instance is running, so fix the cause and run `canton-devkit localnet topology verify %s`", strings.Join(failed, ", "), name)
	prog.FailStep(StepVerify, fmt.Sprintf("%d declared %s not met", len(failed), plural(len(failed), "check is", "checks are")), WithCode(cause, ErrCodeVerify))
	return ExitCheckFailed
}

func TopologyStatus(name string) (types.TopologyStatusResponse, error) {
	name, err := resolveInstanceName(name)
	if err != nil {
		return types.TopologyStatusResponse{}, err
	}
	s, err := registry.Read(name)
	if err != nil {
		return types.TopologyStatusResponse{}, err
	}
	if s.Topology == nil || s.Topology.Digest == "" {
		return types.TopologyStatusResponse{}, fmt.Errorf("%s: %w", name, ErrNoTopology)
	}
	plan, err := readSavedPlan(name)
	if err != nil {
		return types.TopologyStatusResponse{}, err
	}
	if plan == nil {
		return types.TopologyStatusResponse{}, fmt.Errorf("%s has no saved topology plan yet; run `canton-devkit localnet up %s`", name, name)
	}
	last, err := LastVerifyReport(name)
	if err != nil {
		return types.TopologyStatusResponse{}, err
	}
	for i := range plan.Packages {
		for j := range plan.Packages[i].DARs {
			d := &plan.Packages[i].DARs[j]
			_, statErr := os.Stat(d.Path)
			d.Exists = statErr == nil
		}
	}
	return types.TopologyStatusResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		Status:        string(s.Status),
		Source:        s.Topology.Source,
		Plan:          plan,
		LastVerify:    last,
	}, nil
}
