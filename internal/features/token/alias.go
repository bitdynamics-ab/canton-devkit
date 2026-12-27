package token

import (
	"sort"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func ResolveAlias(parties map[string]registry.PartyRef, name string) string {
	if name == "" {
		return ""
	}
	if ref, ok := parties[name]; ok && ref.PartyID != "" {
		return ref.PartyID
	}
	return name
}

func AliasFor(parties map[string]registry.PartyRef, partyID string) string {
	if partyID == "" {
		return ""
	}
	matches := make([]string, 0, 1)
	for alias, ref := range parties {
		if ref.PartyID == partyID {
			matches = append(matches, alias)
		}
	}
	if len(matches) == 0 {
		return ""
	}
	sort.Strings(matches)
	return matches[0]
}

func ShortLabel(parties map[string]registry.PartyRef, partyID string) string {
	if a := AliasFor(parties, partyID); a != "" {
		return a
	}
	if i := strings.Index(partyID, "::"); i > 0 {
		return partyID[:i]
	}
	return partyID
}

func partiesFromState(instance string) []string {
	if instance == "" {
		return nil
	}
	state, err := registry.Read(instance)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(state.Parties))
	for _, ref := range state.Parties {
		if ref.PartyID != "" {
			out = append(out, ref.PartyID)
		}
	}
	sort.Strings(out)
	return out
}

func aliasMapForInstance(instance string) map[string]registry.PartyRef {
	if instance == "" {
		return map[string]registry.PartyRef{}
	}
	state, err := registry.Read(instance)
	if err != nil || state.Parties == nil {
		return map[string]registry.PartyRef{}
	}
	return state.Parties
}

func hostingRole(instance, partyID string) string {
	if instance == "" {
		return ""
	}
	state, err := registry.Read(instance)
	if err != nil {
		return ""
	}
	for _, ref := range state.Parties {
		if ref.PartyID == partyID {
			return ref.Role
		}
	}
	role := ""
	for _, name := range participants.Names(state) {
		if strings.HasPrefix(partyID, builtinPartyPrefix(name)) && len(name) > len(role) {
			role = name
		}
	}
	return role
}

func builtinPartyPrefix(validator string) string {
	return strings.ReplaceAll(validator, "-", "_") + "_"
}

func PartyAliasMap(instance string) map[string]string {
	out := map[string]string{}
	for _, ref := range aliasMapForInstance(instance) {
		if ref.PartyID != "" {
			out[ref.PartyID] = ref.Alias
		}
	}
	return out
}
