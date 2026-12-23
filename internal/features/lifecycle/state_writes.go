package lifecycle

import (
	"errors"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func update(name string, mutate func(*registry.State) (bool, error)) (bool, error) {
	release, err := registry.Lock(name)
	if err != nil {
		return false, fmt.Errorf("acquire instance lock: %w", err)
	}
	defer release()

	state, err := registry.Read(name)
	if err != nil {
		return false, fmt.Errorf("read instance state: %w", err)
	}
	changed, err := mutate(state)
	if err != nil || !changed {
		return false, err
	}
	if err := registry.Write(state); err != nil {
		return false, fmt.Errorf("persist instance state: %w", err)
	}
	return true, nil
}

func PutParty(instance string, create func(*registry.State) (registry.PartyRef, error)) (registry.PartyRef, error) {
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
}

func DeleteParty(instance, alias string) (removed bool, err error) {
	return update(instance, func(state *registry.State) (bool, error) {
		if _, ok := state.Parties[alias]; !ok {
			return false, nil
		}
		delete(state.Parties, alias)
		return true, nil
	})
}

func SeedRoleParty(instance string, ref registry.PartyRef) error {
	_, err := update(instance, func(state *registry.State) (bool, error) {
		if _, taken := state.Parties[ref.Alias]; taken {
			return false, nil
		}
		for _, existing := range state.Parties {
			if ref.PartyID != "" && existing.PartyID == ref.PartyID {
				return false, nil
			}
		}
		if state.Parties == nil {
			state.Parties = map[string]registry.PartyRef{}
		}
		state.Parties[ref.Alias] = ref
		return true, nil
	})
	return err
}

func PutToken(instance string, create func(*registry.State) (registry.TokenRef, error)) (registry.TokenRef, error) {
	var ref registry.TokenRef
	_, err := update(instance, func(state *registry.State) (bool, error) {
		created, err := create(state)
		if err != nil {
			return false, err
		}
		if state.Tokens == nil {
			state.Tokens = make(map[string]registry.TokenRef)
		}
		state.Tokens[created.Symbol] = created
		ref = created
		return true, nil
	})
	return ref, err
}

func RestoreState(name string, restore func() (*registry.State, error)) error {
	release, err := registry.Lock(name)
	if err != nil {
		return err
	}
	defer release()

	prior, err := registry.Read(name)
	if err != nil && !errors.Is(err, registry.ErrNotFound) {
		return err
	}
	state, err := restore()
	if err != nil {
		return err
	}
	if localnetconfig.FromFile(prior) {
		state.Topology, state.DataDir = prior.Topology, prior.DataDir
	}
	return registry.Write(state)
}

func MarkStatus(state *registry.State, status registry.Status) error {
	state.Status = status
	return registry.Write(state)
}
