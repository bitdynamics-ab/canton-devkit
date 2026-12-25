package localnetconfig

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

const (
	memoryPerGeneratedValidator    = 700_000_000
	memoryPerDedicatedSynchronizer = 500_000_000
	memoryPerUpstreamRoleOff       = 650_000_000
)

func catalogueVersion(tag string) splice.Version {
	if v, err := splice.Resolve(tag); err == nil {
		return v
	}
	m := releaseTag.FindStringSubmatch(tag)
	if m == nil {
		return splice.Version{Tag: tag}
	}
	return splice.Version{Tag: tag, Major: m[1] + "." + m[2]}
}

func EstimateMemory(plan *types.LocalNetConfigPlan) types.LocalNetConfigMemory {
	v := catalogueVersion(plan.SpliceVersion)
	m := types.LocalNetConfigMemory{BaseMinBytes: splice.MinMemoryFor(v), BaseRecommendedBytes: splice.RecommendedMemoryFor(v)}
	for _, n := range plan.Nodes {
		if n.Origin == OriginGenerated {
			m.GeneratedValidators++
		}
	}
	m.DedicatedSynchronizers = len(plan.Synchronizers) - 1
	for _, r := range plan.UpstreamRoles {
		if !r.On {
			m.UpstreamRolesOff++
		}
	}
	delta := int64(m.GeneratedValidators)*memoryPerGeneratedValidator +
		int64(m.DedicatedSynchronizers)*memoryPerDedicatedSynchronizer -
		int64(m.UpstreamRolesOff)*memoryPerUpstreamRoleOff
	m.MinBytes = uint64(int64(m.BaseMinBytes) + delta)
	m.RecommendedBytes = uint64(int64(m.BaseRecommendedBytes) + delta)
	return m
}

func SpliceMajor(tag string) string {
	return catalogueVersion(tag).Major
}
