package lifecycle

import (
	"context"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darbuild"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type configNetwork interface {
	network.Network
	Close() error
}

var (
	openConfigNetwork = func(s *registry.State) configNetwork { return network.Open(s) }
	buildPackages     = darbuild.Build
	configRetry       = network.DefaultRetry
)

func (r *configRun) preparePackages(ctx context.Context, prog progress.Progress) int {
	if r == nil || len(r.plan.Packages) == 0 {
		return exitcode.ExitSuccess
	}
	prog.StartStep(stepBuildPackages, "")
	dars, err := provision.Prepare(ctx, r.plan, buildPackages)
	if ctx.Err() != nil {
		prog.FailStep(stepBuildPackages, "Interrupted while building the packages of the LocalNet config", nil)
		return exitcode.ExitTimeout
	}
	if err != nil {
		prog.FailStep(stepBuildPackages, "Cannot build or read the packages of the LocalNet config", err)
		return exitcode.ExitUserError
	}
	r.dars = dars
	prog.FinishStep(stepBuildPackages, "")
	return exitcode.ExitSuccess
}

func (r *configRun) apply(ctx context.Context, prog progress.Progress, state *registry.State) int {
	if !r.declaresUsage() {
		return exitcode.ExitSuccess
	}
	prog.StartStep(stepApplyConfig, "")
	net := openConfigNetwork(state)
	defer func() { _ = net.Close() }()
	result, err := provision.Apply(ctx, r.plan, r.dars, net, provision.Options{
		Retry:    configRetry,
		Progress: func(item string, percent int) { prog.UpdateStep(stepApplyConfig, item, percent) },
	})
	if err != nil {
		markFailed(state, prog.Err())
		if ctx.Err() != nil {
			prog.FailStep(stepApplyConfig, "Interrupted while creating what the LocalNet config declares", nil)
			return exitcode.ExitTimeout
		}
		prog.FailStep(stepApplyConfig, "Could not create everything the LocalNet config declares",
			fmt.Errorf("%w\nThe services are still running. Fix the cause and run `%s localnet up %s` again to create what is missing", err, invocation.Name(), state.Name))
		return exitcode.ExitRuntimeFailure
	}
	for _, note := range result.Notes {
		prog.Warn(note)
	}
	state.Topology.ConfigPending = false
	prog.FinishStep(stepApplyConfig, result.String())
	_, _ = fmt.Fprintf(prog.Out(), "LocalNet config: %s.\n", result)
	return exitcode.ExitSuccess
}
