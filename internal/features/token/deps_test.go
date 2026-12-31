package token

import (
	"context"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func registryDeps() Deps {
	update := func(instance string, mutate func(*registry.State) (bool, error)) (bool, error) {
		state, err := registry.Read(instance)
		if err != nil {
			return false, err
		}
		changed, err := mutate(state)
		if err != nil || !changed {
			return false, err
		}
		return true, registry.Write(state)
	}
	return Deps{
		LiveState: func(_ context.Context, name string) (*registry.State, error) { return registry.Read(name) },
		PutParty: func(instance string, create func(*registry.State) (registry.PartyRef, error)) (registry.PartyRef, error) {
			var ref registry.PartyRef
			_, err := update(instance, func(state *registry.State) (bool, error) {
				created, err := create(state)
				if err != nil {
					return false, err
				}
				if state.Parties == nil {
					state.Parties = map[string]registry.PartyRef{}
				}
				state.Parties[created.Alias] = created
				ref = created
				return true, nil
			})
			return ref, err
		},
		DeleteParty: func(instance, alias string) (bool, error) {
			return update(instance, func(state *registry.State) (bool, error) {
				_, ok := state.Parties[alias]
				delete(state.Parties, alias)
				return ok, nil
			})
		},
		SeedRoleParty: func(instance string, ref registry.PartyRef) error {
			_, err := update(instance, func(state *registry.State) (bool, error) {
				if _, taken := state.Parties[ref.Alias]; taken || AliasFor(state.Parties, ref.PartyID) != "" {
					return false, nil
				}
				if state.Parties == nil {
					state.Parties = map[string]registry.PartyRef{}
				}
				state.Parties[ref.Alias] = ref
				return true, nil
			})
			return err
		},
		PutToken: func(instance string, create func(*registry.State) (registry.TokenRef, error)) (registry.TokenRef, error) {
			var ref registry.TokenRef
			_, err := update(instance, func(state *registry.State) (bool, error) {
				created, err := create(state)
				if err != nil {
					return false, err
				}
				if state.Tokens == nil {
					state.Tokens = map[string]registry.TokenRef{}
				}
				state.Tokens[created.Symbol] = created
				ref = created
				return true, nil
			})
			return ref, err
		},
	}
}

func liveDeps(live func(name string) (*registry.State, error)) Deps {
	deps := registryDeps()
	deps.LiveState = func(_ context.Context, name string) (*registry.State, error) { return live(name) }
	return deps
}

func recordedEndpoints(instance string) endpointLookup {
	return registryDeps().endpoints(context.Background(), instance)
}

func recordedEndpoint(t *testing.T, instance, role string) string {
	t.Helper()
	endpoint, err := recordedEndpoints(instance).find(role)
	if err != nil || endpoint == "" {
		t.Fatalf("no endpoint for %s on %s: %v", role, instance, err)
	}
	return endpoint
}

func fixedEndpoint(endpoint string) endpointLookup {
	return func(string) (string, error) { return endpoint, nil }
}
