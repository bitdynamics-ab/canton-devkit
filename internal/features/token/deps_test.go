package token

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"

func registryDeps() Deps {
	update := func(instance string, mutate func(*registry.State) bool) (bool, error) {
		state, err := registry.Read(instance)
		if err != nil {
			return false, err
		}
		if !mutate(state) {
			return false, nil
		}
		return true, registry.Write(state)
	}
	putParty := func(state *registry.State, ref registry.PartyRef) bool {
		if _, taken := state.Parties[ref.Alias]; taken {
			return false
		}
		if state.Parties == nil {
			state.Parties = map[string]registry.PartyRef{}
		}
		state.Parties[ref.Alias] = ref
		return true
	}
	return Deps{
		PutParty: func(instance string, ref registry.PartyRef) (bool, error) {
			return update(instance, func(state *registry.State) bool { return putParty(state, ref) })
		},
		DeleteParty: func(instance, alias string) (bool, error) {
			return update(instance, func(state *registry.State) bool {
				_, ok := state.Parties[alias]
				delete(state.Parties, alias)
				return ok
			})
		},
		SeedRoleParty: func(instance string, ref registry.PartyRef) error {
			_, err := update(instance, func(state *registry.State) bool {
				return AliasFor(state.Parties, ref.PartyID) == "" && putParty(state, ref)
			})
			return err
		},
		PutToken: func(instance string, ref registry.TokenRef) (bool, error) {
			return update(instance, func(state *registry.State) bool {
				if _, taken := state.Tokens[ref.Symbol]; taken {
					return false
				}
				if state.Tokens == nil {
					state.Tokens = map[string]registry.TokenRef{}
				}
				state.Tokens[ref.Symbol] = ref
				return true
			})
		},
	}
}
