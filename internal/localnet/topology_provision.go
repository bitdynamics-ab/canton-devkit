package localnet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

const TopologyProvisionFile = "provision.json"

type provisionClients interface {
	provision.Clients
	Close() error
}

var newProvisionClients = func(state *registry.State) provisionClients {
	return provision.NewStateClients(state)
}

var provisionRetry = provision.DefaultRetry

func (r *topologyRun) provisions(opts *UpOptions) bool {
	return !opts.SkipProvision && provision.Declares(r.plan)
}

func (r *topologyRun) provision(ctx context.Context, prog Progress, state *registry.State, only provision.Phase) (*provision.Report, error) {
	runID := provisionRunID(r.output.Dir)
	if err := writeProvisionReport(r.output.Dir, &provision.Report{Instance: state.Name, RunID: runID, Phases: []provision.PhaseReport{}}); err != nil {
		return nil, fmt.Errorf("record the provisioning run: %w", err)
	}
	clients := newProvisionClients(state)
	defer func() { _ = clients.Close() }()
	report, err := provision.Provision(ctx, r.plan, clients, provision.Options{
		Instance: state.Name,
		RunID:    runID,
		Retry:    provisionRetry,
		Update:   func(detail string, pct int) { prog.UpdateStep(StepProvision, detail, pct) },
		Only:     only,
	})
	if werr := writeProvisionReport(r.output.Dir, report); werr != nil {
		prog.Warn(fmt.Sprintf("could not save the provisioning report: %s", werr))
	}
	return report, err
}

func writeProvisionReport(dir string, report *provision.Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, TopologyProvisionFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func provisionRunID(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, TopologyProvisionFile))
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
