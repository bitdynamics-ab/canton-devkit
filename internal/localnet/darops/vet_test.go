package darops

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
)

type darContents []*adminproto.PackageDescription

func (d darContents) GetDarContents(context.Context, *adminproto.GetDarContentsRequest, ...grpc.CallOption) (*adminproto.GetDarContentsResponse, error) {
	if d == nil {
		return nil, errors.New("DAR not found")
	}
	return &adminproto.GetDarContentsResponse{Packages: d}, nil
}

type fakeVetter struct {
	fakeLedger
	vetted  map[string]map[string]bool
	updates []ledger.VettingUpdate
	fail    map[string]error
}

func (v *fakeVetter) UpdateVettedPackages(_ context.Context, u ledger.VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error) {
	v.updates = append(v.updates, u)
	if err := v.fail[u.SynchronizerID]; err != nil {
		return nil, err
	}
	past := v.vetted[u.SynchronizerID]
	next := maps.Clone(past)
	if next == nil {
		next = map[string]bool{}
	}
	for _, id := range u.Vet {
		next[id] = true
	}
	for _, id := range u.Unvet {
		delete(next, id)
	}
	if !u.DryRun {
		v.vetted[u.SynchronizerID] = next
	}
	return &adminv2.UpdateVettedPackagesResponse{PastVettedPackages: vettedPackages(past), NewVettedPackages: vettedPackages(next)}, nil
}

func vettedPackages(ids map[string]bool) *lapiv2.VettedPackages {
	out := &lapiv2.VettedPackages{}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		out.Packages = append(out.Packages, &lapiv2.VettedPackage{PackageId: id, PackageName: "pkg-" + id, PackageVersion: "1.0.0"})
	}
	return out
}

func (v *fakeVetter) dialer() LedgerVetterDialer {
	return func(context.Context, *registry.State, string) (LedgerVetter, func() error, error) {
		return v, noopClose, nil
	}
}

func twoSynchronizerVetter() *fakeVetter {
	return &fakeVetter{
		fakeLedger: fakeLedger{connected: []ledger.ConnectedSynchronizer{globalSync, appSync}},
		vetted: map[string]map[string]bool{
			globalSync.ID: {"main-a": true, "dep": true},
			appSync.ID:    {"dep": true},
		},
	}
}

func snapshot(v *fakeVetter) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for id, pkgs := range v.vetted {
		out[id] = maps.Clone(pkgs)
	}
	return out
}

var contentsA = darContents{{PackageId: "main-a"}, {PackageId: "dep"}}

func ref(id string) types.DARPackageRef {
	return types.DARPackageRef{PackageID: id, Name: "pkg-" + id, Version: "1.0.0"}
}

func TestUpdateVettingDryRunReportsEverySynchronizerAndChangesNothing(t *testing.T) {
	v := twoSynchronizerVetter()
	before := snapshot(v)
	changes, err := UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{MainID: "main-a", Vet: true, DryRun: true})
	if err != nil {
		t.Fatalf("UpdateVetting: %v", err)
	}
	want := []types.DARVettingChange{
		{Synchronizer: "app-synchronizer", Added: []types.DARPackageRef{ref("main-a")}},
		{Synchronizer: "global"},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %+v", changes)
	}
	for _, u := range v.updates {
		if !u.DryRun || !reflect.DeepEqual(u.Vet, []string{"main-a", "dep"}) {
			t.Errorf("update = %+v", u)
		}
	}
	if len(v.updates) != 2 || !reflect.DeepEqual(v.vetted, before) {
		t.Errorf("updates %+v, vetted %v", v.updates, v.vetted)
	}
}

func TestUpdateVettingAppliesOnTheChosenSynchronizerAfterValidating(t *testing.T) {
	v := twoSynchronizerVetter()
	changes, err := UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{MainID: "main-a", Synchronizers: []string{"app-synchronizer"}, Vet: true})
	if err != nil {
		t.Fatalf("UpdateVetting: %v", err)
	}
	if !reflect.DeepEqual(changes, []types.DARVettingChange{{Synchronizer: "app-synchronizer", Added: []types.DARPackageRef{ref("main-a")}}}) {
		t.Errorf("changes = %+v", changes)
	}
	if len(v.updates) != 2 || !v.updates[0].DryRun || v.updates[1].DryRun || v.updates[1].SynchronizerID != appSync.ID {
		t.Errorf("updates = %+v", v.updates)
	}
	if !v.vetted[appSync.ID]["main-a"] || !reflect.DeepEqual(v.vetted[globalSync.ID], map[string]bool{"main-a": true, "dep": true}) {
		t.Errorf("vetted = %v", v.vetted)
	}
}

func TestUpdateVettingSubmitsNothingWhenAnyTargetFailsValidation(t *testing.T) {
	v := twoSynchronizerVetter()
	v.fail = map[string]error{globalSync.ID: errors.New("TOPOLOGY_DEPENDENCIES_NOT_VETTED")}
	before := snapshot(v)
	changes, err := UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{MainID: "main-a", Vet: true})
	if err == nil || err.Error() != "vet main-a on global: TOPOLOGY_DEPENDENCIES_NOT_VETTED" || changes != nil {
		t.Fatalf("UpdateVetting = %+v, %v", changes, err)
	}
	for _, u := range v.updates {
		if !u.DryRun {
			t.Errorf("submitted %+v", u)
		}
	}
	if !reflect.DeepEqual(v.vetted, before) {
		t.Errorf("vetted = %v", v.vetted)
	}

	v.updates = nil
	changes, err = UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{MainID: "main-a", Vet: true, DryRun: true})
	if err == nil || len(changes) != 1 || changes[0].Synchronizer != "app-synchronizer" {
		t.Errorf("dry run = %+v, %v", changes, err)
	}
}

func TestUpdateVettingUnvetsTheMainPackageOnly(t *testing.T) {
	v := twoSynchronizerVetter()
	changes, err := UpdateVetting(context.Background(), darContents(nil), v.dialer(), VettingRequest{MainID: "main-a", Synchronizers: []string{globalSync.ID}})
	if err != nil {
		t.Fatalf("UpdateVetting: %v", err)
	}
	if !reflect.DeepEqual(changes, []types.DARVettingChange{{Synchronizer: "global", Removed: []types.DARPackageRef{ref("main-a")}}}) {
		t.Errorf("changes = %+v", changes)
	}
	if !reflect.DeepEqual(v.updates[1].Unvet, []string{"main-a"}) || v.updates[1].Vet != nil {
		t.Errorf("updates = %+v", v.updates)
	}
	if !reflect.DeepEqual(v.vetted[globalSync.ID], map[string]bool{"dep": true}) {
		t.Errorf("vetted = %v", v.vetted)
	}
}

func TestUpdateVettingUnvetNeedsASynchronizerWhenThereAreSeveral(t *testing.T) {
	v := twoSynchronizerVetter()
	_, err := UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{Participant: "app-provider", MainID: "main-a"})
	var required *SynchronizerRequiredError
	if !errors.As(err, &required) || err.Error() != "app-provider is connected to 2 synchronizers; pass `--synchronizer`" || len(v.updates) != 0 {
		t.Fatalf("UpdateVetting = %v, updates %+v", err, v.updates)
	}
	v.connected = []ledger.ConnectedSynchronizer{globalSync}
	if _, err := UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{MainID: "main-a"}); err != nil || len(v.updates) != 2 {
		t.Errorf("single synchronizer = %v, updates %+v", err, v.updates)
	}
}

func TestUpdateVettingRejectsBadInput(t *testing.T) {
	v := twoSynchronizerVetter()
	if _, err := UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{MainID: "main-a", Synchronizers: []string{"other"}, Vet: true}); !errors.Is(err, ledger.ErrUnknownSynchronizer) {
		t.Errorf("unknown synchronizer = %v", err)
	}
	if _, err := UpdateVetting(context.Background(), darContents(nil), v.dialer(), VettingRequest{MainID: "main-a", Vet: true}); err == nil || err.Error() != "read DAR main-a: DAR not found" {
		t.Errorf("missing DAR = %v", err)
	}
	v.connErr = errors.New("unavailable")
	if _, err := UpdateVetting(context.Background(), contentsA, v.dialer(), VettingRequest{Participant: "sv", MainID: "main-a", Vet: true}); err == nil || err.Error() != "look up the synchronizers of sv: unavailable" {
		t.Errorf("lookup failure = %v", err)
	}
	if len(v.updates) != 0 {
		t.Errorf("updates = %+v", v.updates)
	}
}
