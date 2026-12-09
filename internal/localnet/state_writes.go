package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func update(name string, mutate func(*registry.State) bool) (bool, error) {
	release, err := registry.Lock(name)
	if err != nil {
		return false, fmt.Errorf("acquire instance lock: %w", err)
	}
	defer release()

	state, err := registry.Read(name)
	if err != nil {
		return false, fmt.Errorf("read instance state: %w", err)
	}
	if !mutate(state) {
		return false, nil
	}
	if err := registry.Write(state); err != nil {
		return false, fmt.Errorf("persist instance state: %w", err)
	}
	return true, nil
}

func PutParty(instance string, ref registry.PartyRef) (added bool, err error) {
	return update(instance, func(state *registry.State) bool {
		if _, taken := state.Parties[ref.Alias]; taken {
			return false
		}
		if state.Parties == nil {
			state.Parties = map[string]registry.PartyRef{}
		}
		state.Parties[ref.Alias] = ref
		return true
	})
}

func DeleteParty(instance, alias string) (removed bool, err error) {
	return update(instance, func(state *registry.State) bool {
		if _, ok := state.Parties[alias]; !ok {
			return false
		}
		delete(state.Parties, alias)
		return true
	})
}

func SeedRoleParty(instance string, ref registry.PartyRef) error {
	_, err := update(instance, func(state *registry.State) bool {
		if _, taken := state.Parties[ref.Alias]; taken {
			return false
		}
		for _, existing := range state.Parties {
			if ref.PartyID != "" && existing.PartyID == ref.PartyID {
				return false
			}
		}
		if state.Parties == nil {
			state.Parties = map[string]registry.PartyRef{}
		}
		state.Parties[ref.Alias] = ref
		return true
	})
	return err
}

func PutToken(instance string, ref registry.TokenRef) (added bool, err error) {
	return update(instance, func(state *registry.State) bool {
		if _, taken := state.Tokens[ref.Symbol]; taken {
			return false
		}
		if state.Tokens == nil {
			state.Tokens = make(map[string]registry.TokenRef)
		}
		state.Tokens[ref.Symbol] = ref
		return true
	})
}

func RestoreState(name string, restore func() (*registry.State, error)) error {
	release, err := registry.Lock(name)
	if err != nil {
		return err
	}
	defer release()

	state, err := restore()
	if err != nil {
		return err
	}
	return registry.Write(state)
}

func MarkStatus(state *registry.State, status registry.Status) error {
	state.Status = status
	return registry.Write(state)
}
