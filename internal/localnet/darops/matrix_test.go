package darops

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func ledgersByParticipant(ledgers map[string]*fakeLedger) LedgerDialer {
	return func(_ context.Context, _ *registry.State, participant string) (LedgerReader, func() error, error) {
		l, ok := ledgers[participant]
		if !ok {
			return nil, nil, errors.New("ledger port not recorded")
		}
		return l, noopClose, nil
	}
}

func matrixFixture() (*registry.State, map[string]*fakeLedger) {
	provider := newFakePackages()
	provider.markVetted("main-a", globalSync.ID)
	provider.markVetted("main-a", appSync.ID)
	provider.markVetted("main-b", appSync.ID)
	user := newFakePackages()
	user.markVetted("main-a", globalSync.ID)
	return stateWith("app-provider", "app-user", "sv"), map[string]*fakeLedger{
		"app-provider": {pkgs: provider, connected: []ledger.ConnectedSynchronizer{globalSync, appSync}},
		"app-user":     {pkgs: user, connected: []ledger.ConnectedSynchronizer{appSync, globalSync}},
		"sv":           {pkgs: newFakePackages()},
	}
}

func TestVettingMatrixHasACellPerParticipantAndSynchronizer(t *testing.T) {
	st, ledgers := matrixFixture()
	m, err := VettingMatrix(context.Background(), Dialers{Ledger: ledgersByParticipant(ledgers)},
		MatrixRequest{State: st, MainIDs: []string{"main-a", "main-b"}})
	if err != nil {
		t.Fatalf("VettingMatrix: %v", err)
	}
	want := map[string][]types.DARVettingRow{
		"main-a": {
			{Role: "app-provider", Participant: "app-provider", Synchronizer: "app-synchronizer", Vetted: true},
			{Role: "app-provider", Participant: "app-provider", Synchronizer: "global", Vetted: true},
			{Role: "app-user", Participant: "app-user", Synchronizer: "app-synchronizer"},
			{Role: "app-user", Participant: "app-user", Synchronizer: "global", Vetted: true},
			{Role: "sv", Participant: "sv", Error: "not connected to a synchronizer"},
		},
		"main-b": {
			{Role: "app-provider", Participant: "app-provider", Synchronizer: "app-synchronizer", Vetted: true},
			{Role: "app-provider", Participant: "app-provider", Synchronizer: "global"},
			{Role: "app-user", Participant: "app-user", Synchronizer: "app-synchronizer"},
			{Role: "app-user", Participant: "app-user", Synchronizer: "global"},
			{Role: "sv", Participant: "sv", Error: "not connected to a synchronizer"},
		},
	}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("matrix =\n%+v\nwant\n%+v", m, want)
	}
	if got := ledgers["app-provider"].filters; len(got) != 1 || !reflect.DeepEqual(got[0].PackageIDs, []string{"main-a", "main-b"}) {
		t.Errorf("one ListVettedPackages call per participant, got %+v", got)
	}
}

func TestVettingMatrixFiltersSynchronizers(t *testing.T) {
	st, ledgers := matrixFixture()
	m, err := VettingMatrix(context.Background(), Dialers{Ledger: ledgersByParticipant(ledgers)},
		MatrixRequest{State: st, MainIDs: []string{"main-a"}, Synchronizers: []string{appSync.ID}})
	if err != nil {
		t.Fatalf("VettingMatrix: %v", err)
	}
	var cells []string
	for _, r := range m["main-a"] {
		cells = append(cells, r.Participant+"@"+r.Synchronizer)
	}
	if !reflect.DeepEqual(cells, []string{"app-provider@app-synchronizer", "app-user@app-synchronizer", "sv@"}) {
		t.Errorf("cells = %v", cells)
	}

	_, err = VettingMatrix(context.Background(), Dialers{Ledger: ledgersByParticipant(ledgers)},
		MatrixRequest{State: st, MainIDs: []string{"main-a"}, Synchronizers: []string{"other"}})
	if !errors.Is(err, ledger.ErrUnknownSynchronizer) {
		t.Errorf("unknown synchronizer error = %v", err)
	}
}

func TestVettingMatrixFallsBackPerParticipant(t *testing.T) {
	st, ledgers := matrixFixture()
	delete(ledgers, "sv")
	adminDial := listDialer(func(admin.Config) (*stubLister, error) {
		return &stubLister{dars: []*adminproto.DarDescription{{Main: "main-a"}}}, nil
	})
	m, err := VettingMatrix(context.Background(), Dialers{Admin: adminDial, Ledger: ledgersByParticipant(ledgers)},
		MatrixRequest{State: st, MainIDs: []string{"main-a"}})
	if err != nil {
		t.Fatalf("VettingMatrix: %v", err)
	}
	rows := m["main-a"]
	if last := rows[len(rows)-1]; last != (types.DARVettingRow{Role: "sv", Participant: "sv", Vetted: true}) {
		t.Errorf("sv row = %+v", last)
	}
}

func TestVettingMatrixSkipsTheSynchronizerCheckWithoutLedgerData(t *testing.T) {
	adminDial := listDialer(func(admin.Config) (*stubLister, error) { return &stubLister{}, nil })
	_, err := VettingMatrix(context.Background(), Dialers{Admin: adminDial, Ledger: failingLedger},
		MatrixRequest{State: stateWith("app-provider"), MainIDs: []string{"main-a"}, Synchronizers: []string{"global"}})
	if err != nil {
		t.Errorf("VettingMatrix = %v", err)
	}
}
