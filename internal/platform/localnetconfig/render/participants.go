package render

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func portMap(p types.LocalNetConfigNodePorts) map[string]int {
	out := map[string]int{}
	for api, port := range map[string]int{
		registry.PortLedger:         p.Ledger,
		registry.PortAdmin:          p.Admin,
		registry.PortJSON:           p.JSON,
		registry.PortValidatorAdmin: p.ValidatorAdmin,
	} {
		if port > 0 {
			out[api] = port
		}
	}
	return out
}

func Participants(plan *types.LocalNetConfigPlan) []registry.Participant {
	builtins := map[string]registry.Participant{}
	for _, p := range registry.BuiltinTopology(plan.SpliceVersion, nil, nil, nil).Participants {
		builtins[p.Name] = p
	}
	aliases := map[string]string{}
	for _, s := range plan.Synchronizers {
		aliases[s.Name] = s.Alias
	}
	out := make([]registry.Participant, 0, len(plan.Nodes))
	for _, n := range plan.Nodes {
		p, builtin := builtins[n.Name]
		if !builtin {
			p = registry.Participant{
				Name:          n.Name,
				Kind:          registry.ParticipantKindValidator,
				InternalPorts: portMap(n.Ports),
				Auth:          registry.ParticipantAuth{Mode: registry.AuthModeLocalNetHS256, User: LedgerUser, Audience: Audience},
			}
		}
		p.Synchronizers = nil
		for _, c := range n.Synchronizers {
			p.Synchronizers = append(p.Synchronizers, aliases[c.Synchronizer])
		}
		if hp := portMap(n.HostPorts); len(hp) > 0 {
			p.HostPorts = hp
		}
		out = append(out, p)
	}
	return out
}
