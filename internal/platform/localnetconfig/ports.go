package localnetconfig

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const (
	ValidatorPortBase      = 20000
	DedicatedSyncPortBase  = 15000
	portBlock              = 100
	ledgerSuffix           = 1
	adminSuffix            = 2
	validatorAdminSuffix   = 3
	grpcHealthSuffix       = 61
	jsonSuffix             = 75
	upstreamHostPortOffset = 10
	upstreamHostPortBlock  = 10
	upstreamHostJSONSuffix = 5
)

var upstreamHostSlots = map[string]int{SVName: 0, AppProvider: 1, AppUser: 2}

func ValidatorPorts(slot int) types.TopologyNodePorts {
	b := ValidatorPortBase + portBlock*slot
	return types.TopologyNodePorts{
		HTTPHealth:     b,
		Ledger:         b + ledgerSuffix,
		Admin:          b + adminSuffix,
		ValidatorAdmin: b + validatorAdminSuffix,
		GRPCHealth:     b + grpcHealthSuffix,
		JSON:           b + jsonSuffix,
	}
}

func ValidatorHostPorts(basePort, slot int) types.TopologyNodePorts {
	if basePort == 0 {
		return types.TopologyNodePorts{}
	}
	b := basePort + portBlock*slot
	return types.TopologyNodePorts{
		Ledger:         b + ledgerSuffix,
		Admin:          b + adminSuffix,
		ValidatorAdmin: b + validatorAdminSuffix,
		JSON:           b + jsonSuffix,
	}
}

func UpstreamPorts(name string) types.TopologyNodePorts {
	p := registry.BuiltinInternalPorts(name)
	return types.TopologyNodePorts{
		Ledger:         p[registry.PortLedger],
		Admin:          p[registry.PortAdmin],
		JSON:           p[registry.PortJSON],
		ValidatorAdmin: p[registry.PortValidatorAdmin],
	}
}

func UpstreamHostPorts(basePort int, name string) types.TopologyNodePorts {
	if basePort == 0 {
		return types.TopologyNodePorts{}
	}
	b := basePort + upstreamHostPortOffset + upstreamHostPortBlock*upstreamHostSlots[name]
	return types.TopologyNodePorts{
		Ledger: b + ledgerSuffix,
		Admin:  b + adminSuffix,
		JSON:   b + upstreamHostJSONSuffix,
	}
}

func SyncPortsFor(slot int) types.TopologySyncPorts {
	b := DedicatedSyncPortBase + portBlock*slot
	return types.TopologySyncPorts{
		MediatorAdmin:   b + 7,
		SequencerPublic: b + 8,
		SequencerAdmin:  b + 9,
		BFTPeer:         b + 10,
		SequencerHealth: b + 62,
		MediatorHealth:  b + 63,
	}
}

func assignSlots(names []string, prior map[string]int) map[string]int {
	slots := map[string]int{}
	used := map[int]bool{}
	for _, name := range names {
		if s, ok := prior[name]; ok && s > 0 && !used[s] {
			slots[name] = s
			used[s] = true
		}
	}
	next := 1
	for _, name := range names {
		if _, ok := slots[name]; ok {
			continue
		}
		for used[next] {
			next++
		}
		slots[name] = next
		used[next] = true
	}
	return slots
}

const maxPort = 65535

func nodePortList(p types.TopologyNodePorts) []int {
	return []int{p.HTTPHealth, p.Ledger, p.Admin, p.ValidatorAdmin, p.GRPCHealth, p.JSON}
}

func syncPortList(p types.TopologySyncPorts) []int {
	return []int{p.MediatorAdmin, p.SequencerPublic, p.SequencerAdmin, p.BFTPeer, p.SequencerHealth, p.MediatorHealth}
}

func (p *planner) checkPorts() {
	paths := map[string]string{SVName: SVName}
	for i, v := range p.f.Validators.List {
		paths[v.Name] = itemPath("validators", i)
	}
	inside := map[int]string{}
	published := map[int]string{}
	for _, n := range p.plan.Nodes {
		p.claimPorts(inside, paths[n.Name], n.Name, "container", nodePortList(n.Ports))
		p.claimPorts(published, paths[n.Name], n.Name, "host", nodePortList(n.HostPorts))
	}
	for _, s := range p.plan.Synchronizers {
		if s.Ports != nil {
			p.claimPorts(inside, childPath("dedicatedSynchronizers", s.Name), s.Name, "container", syncPortList(*s.Ports))
		}
	}
}

func (p *planner) claimPorts(owners map[int]string, path, owner, kind string, ports []int) {
	for _, port := range ports {
		other, taken := owners[port]
		switch {
		case port == 0:
			continue
		case port > maxPort:
			p.errorf(path, CodeInvalid, "%s port %d for %s is above %d", kind, port, owner, maxPort)
			return
		case taken:
			p.errorf(path, CodeInvalid, "%s port %d for %s is already used by %s", kind, port, owner, other)
			return
		}
		owners[port] = owner
	}
}
