package localnet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/remote/tunnel"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

var ErrNoPorts = errors.New("the instance has no published ports yet")

type TunnelPlanOptions struct {
	Name   string
	Format string
	Target tunnel.Target
}

func TunnelPlan(name string, target tunnel.Target) (types.TunnelPlanResponse, error) {
	plan, _, _, err := tunnelPlan(name, target)
	return plan, err
}

func tunnelPlan(name string, target tunnel.Target) (types.TunnelPlanResponse, tunnel.Target, *registry.State, error) {
	if err := target.Validate(); err != nil {
		return types.TunnelPlanResponse{}, target, nil, err
	}
	s, err := registry.Read(name)
	if err != nil {
		return types.TunnelPlanResponse{}, target, nil, err
	}
	if len(s.Ports) == 0 {
		return types.TunnelPlanResponse{}, target, s, fmt.Errorf("%s: %w", name, ErrNoPorts)
	}
	if target.Destination == "" {
		target = remoteTarget(name, s)
	}
	forwards := tunnel.Plan(publishedPorts(s))
	return types.TunnelPlanResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		Target:        target.Destination,
		Forwards:      forwards,
		Command:       tunnel.Line(tunnel.Command(target, forwards)),
	}, target, s, nil
}

func publishedPorts(s *registry.State) map[string]int {
	if s.Topology == nil || len(s.Topology.Participants) == 0 {
		return s.Ports
	}
	served := map[string]bool{}
	for _, p := range s.Topology.Participants {
		if p.UIPortKey != "" {
			served[p.UIPortKey] = true
		}
	}
	ports := make(map[string]int, len(s.Ports))
	for key, port := range s.Ports {
		if class, _ := tunnel.Classify(key); class == tunnel.ClassGateway && !served[key] {
			continue
		}
		ports[key] = port
	}
	return ports
}

func remoteTarget(name string, s *registry.State) tunnel.Target {
	in, err := savedTopologyInput(name, s)
	if err != nil || in == nil {
		return tunnel.Target{}
	}
	f, _ := topology.Parse(in.YAML)
	if f == nil || f.Remote == nil || f.Remote.Host == "" {
		return tunnel.Target{}
	}
	dest := f.Remote.Host
	if f.Remote.User != "" {
		dest = f.Remote.User + "@" + dest
	}
	t := tunnel.Target{Destination: dest, Port: f.Remote.Port, IdentityFile: f.Remote.IdentityFile}
	if t.Validate() != nil {
		return tunnel.Target{}
	}
	return t
}

func RunTunnelPlan(out, errw io.Writer, opts TunnelPlanOptions) int {
	name, err := resolveInstanceName(opts.Name)
	if err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return ExitUserError
	}
	plan, target, state, err := tunnelPlan(name, opts.Target)
	switch {
	case errors.Is(err, registry.ErrNotFound):
		_, _ = fmt.Fprintf(errw, "instance %q not registered\n", name)
		return ExitUserError
	case errors.Is(err, ErrNoPorts):
		_, _ = fmt.Fprintf(errw, "%s; start it with `canton-devkit localnet start %s`\n", err, name)
		return ExitUserError
	case err != nil:
		_, _ = fmt.Fprintln(errw, err)
		return ExitUserError
	}
	if state.Status != registry.StatusRunning {
		_, _ = fmt.Fprintf(errw, "warning: %s is %s; Docker may publish other ports when it starts again\n", name, state.Status)
	}
	if opts.Format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(plan); err != nil {
			_, _ = fmt.Fprintln(errw, err)
			return ExitRuntimeFailure
		}
		return ExitSuccess
	}
	_, _ = fmt.Fprintln(out, tunnel.Lines(tunnel.Command(target, plan.Forwards)))
	if plan.Target == "" {
		_, _ = fmt.Fprintf(errw, "Replace %s with the SSH login of the host %s runs on, or pass --ssh.\n", tunnel.Placeholder, name)
	}
	return ExitSuccess
}
