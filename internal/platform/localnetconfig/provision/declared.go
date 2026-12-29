package provision

import (
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig/network"
)

type PartyRef struct {
	Node string
	Hint string
}

func Parties(plan *types.LocalNetConfigPlan) []PartyRef {
	var out []PartyRef
	add := func(node, hint string) {
		if ref := (PartyRef{Node: node, Hint: hint}); hint != "" && !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	for _, p := range plan.Parties {
		add(p.Node, p.Hint)
	}
	for _, u := range plan.Users {
		add(u.Node, u.PrimaryParty)
		for _, p := range u.Parties {
			add(u.Node, p.Hint)
		}
	}
	return out
}

func Funded(plan *types.LocalNetConfigPlan) []types.LocalNetConfigPartyPlan {
	return slices.DeleteFunc(slices.Clone(plan.Parties), func(p types.LocalNetConfigPartyPlan) bool { return p.Amulets == "" })
}

func Alias(plan *types.LocalNetConfigPlan, synchronizer string) string {
	for _, s := range plan.Synchronizers {
		if s.Name == synchronizer {
			return s.Alias
		}
	}
	return synchronizer
}

func Aliases(plan *types.LocalNetConfigPlan, node string) []string {
	var out []string
	for _, n := range plan.Nodes {
		if n.Name != node {
			continue
		}
		for _, c := range n.Synchronizers {
			out = append(out, Alias(plan, c.Synchronizer))
		}
	}
	return out
}

func Rights(u types.LocalNetConfigUserPlan, id network.Identity) []network.Right {
	var out []network.Right
	add := func(kind, party string) {
		if r := (network.Right{Kind: kind, Party: party}); !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if u.PrimaryParty != "" {
		add(string(localnetconfig.RightCanActAs), id.PartyID(u.PrimaryParty))
	}
	for _, kind := range u.Rights {
		if slices.Contains(localnetconfig.PartyRights, localnetconfig.PartyRight(kind)) {
			add(kind, id.PartyID(u.PrimaryParty))
		} else {
			add(kind, "")
		}
	}
	for _, p := range u.Parties {
		for _, kind := range p.Rights {
			add(kind, id.PartyID(p.Hint))
		}
	}
	return out
}
