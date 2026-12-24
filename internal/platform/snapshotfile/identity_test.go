package snapshotfile

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

type fakeLedger struct {
	id            string
	synchronizers []ledger.ConnectedSynchronizer
	err           error
}

func (f fakeLedger) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: f.id}, f.err
}

func (f fakeLedger) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return f.synchronizers, nil
}

func dialFakes(ledgers map[string]fakeLedger, open *int) darops.LedgerDialer {
	return func(_ context.Context, _ *registry.State, name string) (darops.LedgerReader, func() error, error) {
		l, ok := ledgers[name]
		if !ok {
			return nil, nil, errors.New("connection refused")
		}
		*open++
		return l, func() error { *open--; return nil }, nil
	}
}

func TestReadLiveIDs(t *testing.T) {
	global := ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220aa"}
	settlement := ledger.ConnectedSynchronizer{Alias: "settlement", ID: "settlement::1220bb"}
	audit := ledger.ConnectedSynchronizer{Alias: "audit", ID: "audit::1220cc"}
	ledgers := func() map[string]fakeLedger {
		return map[string]fakeLedger{
			"app-provider": {id: "participant::1220p", synchronizers: []ledger.ConnectedSynchronizer{audit, global, settlement}},
			"app-user":     {id: "participant::1220u", synchronizers: []ledger.ConnectedSynchronizer{global}},
			"sv":           {id: "sv::1220s", synchronizers: []ledger.ConnectedSynchronizer{global}},
		}
	}
	state := registry.NewState("demo", "0.10.6")
	state.Topology = registry.BuiltinTopology("0.10.6", nil, nil, nil)
	state.Topology.Synchronizers = append(state.Topology.Synchronizers,
		registry.Synchronizer{Alias: "settlement"}, registry.Synchronizer{Alias: "offline"})

	open := 0
	ids, err := ReadLiveIDs(context.Background(), state, dialFakes(ledgers(), &open))
	if err != nil {
		t.Fatal(err)
	}
	want := LiveIDs{
		Participants: []types.TopologyParticipant{
			{Name: "app-provider", ParticipantID: "participant::1220p"},
			{Name: "app-user", ParticipantID: "participant::1220u"},
			{Name: "sv", ParticipantID: "sv::1220s"},
		},
		Synchronizers: []types.SnapshotSynchronizer{
			{Alias: "global", ID: "global-domain::1220aa"},
			{Alias: "settlement", ID: "settlement::1220bb"},
			{Alias: "audit", ID: "audit::1220cc"},
		},
	}
	if !reflect.DeepEqual(ids, want) || open != 0 {
		t.Errorf("ids = %+v, want %+v; %d connections left open", ids, want, open)
	}

	silent, gone := ledgers(), ledgers()
	silent["app-user"] = fakeLedger{err: errors.New("connection refused")}
	delete(gone, "app-user")
	for name, broken := range map[string]map[string]fakeLedger{"no answer": silent, "no connection": gone} {
		ids, err := ReadLiveIDs(context.Background(), state, dialFakes(broken, &open))
		if err == nil || err.Error() != "participant app-user did not report its ID: connection refused" || len(ids.Participants) != 0 || open != 0 {
			t.Errorf("%s: ids = %+v, err = %v; %d connections left open", name, ids, err, open)
		}
	}
}

func TestReaderIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, header, state, stateName, want string
		wantErr                              bool
	}{
		{name: "the header wins", header: "ci-main", state: "other", stateName: "ci-2", want: "ci-main"},
		{name: "then the record", state: "ci-main", stateName: "ci-2", want: "ci-main"},
		{name: "an older archive has only the name", stateName: "ci-2", want: "ci-2"},
		{name: "nothing recorded"},
		{name: "not an instance name", header: "a\nIMAGE_REPO=example.com/", stateName: "ci-2", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Reader{Header: &types.Snapshot{Identity: tc.header}}
			got, err := r.Identity(&registry.State{Name: tc.stateName, Identity: tc.state})
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("identity = %q, %v", got, err)
			}
		})
	}
}
