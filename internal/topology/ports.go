package topology

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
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
