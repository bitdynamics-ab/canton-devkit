package lifecycle

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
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

func RestoreState(name string, restore func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error {
	release, err := registry.Lock(name)
	if err != nil {
		return err
	}
	defer release()

	prior, priorErr := registry.Read(name)
	recreate := priorErr == nil && (prior.RestorePending || prior.RemovalPending || needsUp(prior) != "")
	state, config, err := restore(func() error {
		if priorErr != nil {
			return priorErr
		}
		prior.RestorePending = true
		return registry.Write(prior)
	})
	if err != nil {
		return err
	}
	state.RestorePending, state.RemovalPending = false, false
	forgetEndpoints(state.Topology)
	state.RecreateContainers = recreate || priorErr == nil && !sameContainers(prior, state)
	if priorErr == nil {
		keepInstanceFiles(prior, state)
		if err := replaceConfigFiles(registry.DataDirFor(name), config); err != nil {
			return fmt.Errorf("replace the LocalNet config of %q: %w", name, err)
		}
	}
	return registry.Write(state)
}

func keepInstanceFiles(prior, state *registry.State) {
	if len(state.Profiles) == 0 {
		state.Profiles = append(composeProfiles(state), profilesFromComposeFiles(state.ComposeFiles)...)
	}
	state.ProjectDir, state.DataDir = prior.ProjectDir, prior.DataDir
	state.ComposeFiles, state.GeneratedFiles = prior.ComposeFiles, prior.GeneratedFiles
	state.HostBinding = prior.HostBinding
}

func forgetEndpoints(t *registry.Topology) {
	if t == nil {
		return
	}
	for i := range t.Participants {
		t.Participants[i].Ports = map[string]int{}
		t.Participants[i].Auth.JWT = ""
	}
}

func replaceConfigFiles(dataDir string, config *snapshotfile.ConfigFiles) error {
	for _, file := range []string{localnetconfig.InputFile, localnetconfig.PlanFile, localnetconfig.ProvisionFile, localnetconfig.VerifyFile} {
		if err := os.Remove(filepath.Join(dataDir, localnetconfig.DirName, file)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if config == nil {
		return nil
	}
	return writeConfigFiles(dataDir, config)
}

func writeConfigFiles(dataDir string, config *snapshotfile.ConfigFiles) error {
	dir := filepath.Join(dataDir, localnetconfig.DirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := replaceFile(filepath.Join(dir, localnetconfig.InputFile), config.YAML); err != nil {
		return err
	}
	return replaceFile(filepath.Join(dir, localnetconfig.PlanFile), config.Plan)
}

func sameContainers(a, b *registry.State) bool {
	return partyHint(a) == partyHint(b) && snapshotfile.Fingerprint(a) == snapshotfile.Fingerprint(b) && configDigest(a) == configDigest(b)
}

func configDigest(state *registry.State) string {
	if state.Topology == nil {
		return ""
	}
	return state.Topology.Digest
}

func partyHint(state *registry.State) string {
	return splice.InstanceParams{Name: state.Name, Identity: state.Identity}.PartyHint()
}

func MarkStatus(state *registry.State, status registry.Status) error {
	state.Status = status
	return registry.Write(state)
}
