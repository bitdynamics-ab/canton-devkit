package snapshotfile

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const participantTimeout = 15 * time.Second

type LiveIDs struct {
	Participants  []types.TopologyParticipant
	Synchronizers []types.SnapshotSynchronizer
}

func ReadLiveIDs(ctx context.Context, state *registry.State, dial darops.LedgerDialer) (LiveIDs, error) {
	var ids LiveIDs
	connected := map[string]string{}
	for _, name := range participants.Names(state) {
		id, synchronizers, err := readParticipant(ctx, state, dial, name)
		if err != nil {
			return LiveIDs{}, fmt.Errorf("participant %s did not report its ID: %w", name, err)
		}
		ids.Participants = append(ids.Participants, types.TopologyParticipant{Name: name, ParticipantID: id})
		for _, s := range synchronizers {
			connected[s.Alias] = s.ID
		}
	}
	for _, alias := range declaredFirst(state, connected) {
		if id := connected[alias]; id != "" {
			ids.Synchronizers = append(ids.Synchronizers, types.SnapshotSynchronizer{Alias: alias, ID: id})
		}
	}
	return ids, nil
}

func readParticipant(ctx context.Context, state *registry.State, dial darops.LedgerDialer, name string) (id string, synchronizers []ledger.ConnectedSynchronizer, err error) {
	ctx, cancel := context.WithTimeout(ctx, participantTimeout)
	defer cancel()
	reader, closeFn, err := dial(ctx, state, name)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = closeFn() }()
	resp, err := reader.GetParticipantId(ctx)
	if err != nil {
		return "", nil, err
	}
	synchronizers, _ = reader.ConnectedSynchronizersAll(ctx)
	return resp.GetParticipantId(), synchronizers, nil
}

func declaredFirst(state *registry.State, connected map[string]string) []string {
	var declared []string
	if state.Topology != nil {
		for _, s := range state.Topology.Synchronizers {
			declared = append(declared, s.Alias)
		}
	}
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(connected)), func(alias string) bool {
		return slices.Contains(declared, alias)
	})
	return append(declared, others...)
}

func RecordIdentity(ctx context.Context, state *registry.State, dial darops.LedgerDialer, header *types.Snapshot) error {
	header.Identity = cmp.Or(state.Identity, state.Name)
	header.Fingerprint = Fingerprint(state)
	header.Profiles = state.Profiles
	header.ImageDigests = state.ImageDigests
	ids, err := ReadLiveIDs(ctx, state, dial)
	if err != nil {
		return err
	}
	header.Participants, header.Synchronizers = ids.Participants, ids.Synchronizers
	return nil
}

func (r *Reader) Identity(state *registry.State) (string, error) {
	identity := cmp.Or(r.Header.Identity, state.Identity, state.Name)
	if identity == "" {
		return "", nil
	}
	if err := registry.ValidateName(identity); err != nil {
		return "", fmt.Errorf("corrupt archive: identity: %w", err)
	}
	return identity, nil
}

func Fingerprint(state *registry.State) string {
	if state.Topology != nil {
		return state.Topology.Fingerprint
	}
	return registry.BuiltinTopology(state.SpliceVersion, state.Profiles, nil, nil).Fingerprint
}

func RestorePending(name string) error {
	return fmt.Errorf(
		"the database of %q was not loaded completely from the snapshot, so its nodes cannot start on it. "+
			"Load it again with `localnet down %s` and `localnet restore %s --from <file>`, "+
			"or delete the instance with `localnet remove %s`",
		name, name, name, name)
}
