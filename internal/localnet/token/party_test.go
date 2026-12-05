package token

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

// Regression: the participant can carry stale act/read grants for bare
// alias strings from earlier pre-alias-resolution commands. A bare
// string that matches a known registry alias is a phantom (the real
// party carries a "::" fingerprint) and must be dropped, or it shows as
// a phantom, holdingless duplicate row in the balance matrix. Genuine
// fingerprint-less strings that are NOT aliases are left untouched.
func TestDropPhantomAliases_RemovesBareAliasGrants(t *testing.T) {
	aliases := map[string]struct{}{"issuer": {}, "app-user": {}}
	in := []string{
		"issuer",            // phantom: bare alias
		"issuer::1220abc",   // real party
		"app-user",          // phantom: bare alias
		"app_user::1220def", // real party
		"carol",             // bare but NOT an alias — a genuine dev party, kept
	}
	got := dropPhantomAliases(in, aliases)
	want := []string{"issuer::1220abc", "app_user::1220def", "carol"}
	if len(got) != len(want) {
		t.Fatalf("dropPhantomAliases: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("dropPhantomAliases[%d]: got %q, want %q", i, got[i], want[i])
		}
	}
}

// TestRunPartyNew_RejectsInvalidAlias — validation happens before any
// ledger dial, so this needs no live participant.
func TestRunPartyNew_RejectsInvalidAlias(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	for _, bad := range []string{"", "1bob", "-bob", "bob::x", "Bob"} {
		_, err := RunPartyNew(context.Background(), PartyOptions{Instance: "demo", Alias: bad})
		if !errors.Is(err, ErrAliasInvalid) {
			t.Errorf("alias %q: want ErrAliasInvalid, got %v", bad, err)
		}
	}
}

// TestRunPartyNew_RejectsDuplicateAlias — a name already in the registry
// is rejected before any allocation.
func TestRunPartyNew_RejectsDuplicateAlias(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	s, _ := registry.Read("demo")
	s.Parties = map[string]registry.PartyRef{"bob": {Alias: "bob", PartyID: "bob::1"}}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	_, err := RunPartyNew(context.Background(), PartyOptions{Instance: "demo", Alias: "bob"})
	if !errors.Is(err, ErrAliasInUse) {
		t.Errorf("want ErrAliasInUse, got %v", err)
	}
}

// TestRunPartyList_ReturnsRegisteredSorted — list reads state and sorts
// by alias (no endpoint → no seeding).
func TestRunPartyList_ReturnsRegisteredSorted(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	s, _ := registry.Read("demo")
	s.Parties = map[string]registry.PartyRef{
		"carol": {Alias: "carol", PartyID: "carol::3"},
		"alice": {Alias: "alice", PartyID: "alice::1"},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	got, err := RunPartyList(context.Background(), PartyOptions{Instance: "demo"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 || got[0].Alias != "alice" || got[1].Alias != "carol" {
		t.Errorf("not sorted by alias: %+v", got)
	}
}

// TestRunPartyRemove — forgets an alias; unknown alias errors.
func TestRunPartyRemove(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	s, _ := registry.Read("demo")
	s.Parties = map[string]registry.PartyRef{"bob": {Alias: "bob", PartyID: "bob::1"}}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if err := RunPartyRemove("demo", "bob"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	s2, _ := registry.Read("demo")
	if _, ok := s2.Parties["bob"]; ok {
		t.Error("alias bob still present after remove")
	}
	if err := RunPartyRemove("demo", "ghost"); !errors.Is(err, ErrAliasUnknown) {
		t.Errorf("want ErrAliasUnknown, got %v", err)
	}
}

type fakeSynchronizerSource struct {
	parties   []*adminv2.PartyDetails
	all       []ledger.ConnectedSynchronizer
	allErr    error
	forParty  map[string][]ledger.ConnectedSynchronizer
	forCalled []string
}

func (f *fakeSynchronizerSource) ListKnownParties(context.Context) (*adminv2.ListKnownPartiesResponse, error) {
	return &adminv2.ListKnownPartiesResponse{PartyDetails: f.parties}, nil
}

func (f *fakeSynchronizerSource) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return f.all, f.allErr
}

func (f *fakeSynchronizerSource) ConnectedSynchronizersFor(_ context.Context, party string) ([]ledger.ConnectedSynchronizer, error) {
	f.forCalled = append(f.forCalled, party)
	return f.forParty[party], nil
}

var (
	globalSync = ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	appSync    = ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"}
)

func TestPartySynchronizers(t *testing.T) {
	multi := []ledger.ConnectedSynchronizer{appSync, globalSync}
	cases := []struct {
		name string
		src  *fakeSynchronizerSource
		refs []string
		want []ledger.ConnectedSynchronizer
	}{
		{"default prefers global", &fakeSynchronizerSource{all: multi}, nil, []ledger.ConnectedSynchronizer{globalSync}},
		{"by alias", &fakeSynchronizerSource{all: multi}, []string{"app-synchronizer"}, []ledger.ConnectedSynchronizer{appSync}},
		{"by id", &fakeSynchronizerSource{all: multi}, []string{"global-domain::1220a"}, []ledger.ConnectedSynchronizer{globalSync}},
		{"several in the order given, deduplicated", &fakeSynchronizerSource{all: multi},
			[]string{"global", "app-synchronizer", "global-domain::1220a"}, []ledger.ConnectedSynchronizer{globalSync, appSync}},
		{"default without global takes the first", &fakeSynchronizerSource{all: []ledger.ConnectedSynchronizer{appSync}}, nil, []ledger.ConnectedSynchronizer{appSync}},
		{"default with nothing connected", &fakeSynchronizerSource{}, nil, nil},
		{"falls back to a role-local party", &fakeSynchronizerSource{
			allErr:   errors.New("participant_id not supported"),
			parties:  []*adminv2.PartyDetails{{Party: "app_provider_1::1220", IsLocal: true}},
			forParty: map[string][]ledger.ConnectedSynchronizer{"app_provider_1::1220": {globalSync}},
		}, []string{"global"}, []ledger.ConnectedSynchronizer{globalSync}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := partySynchronizers(context.Background(), tc.src, "app-provider", tc.refs)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestPartySynchronizersRejectsAnUnknownReference(t *testing.T) {
	src := &fakeSynchronizerSource{all: []ledger.ConnectedSynchronizer{globalSync}}
	_, err := partySynchronizers(context.Background(), src, "app-provider", []string{"global", "app-synchronizer"})
	if !errors.Is(err, ledger.ErrUnknownSynchronizer) {
		t.Fatalf("err = %v", err)
	}
	src = &fakeSynchronizerSource{allErr: errors.New("unavailable")}
	if _, err := partySynchronizers(context.Background(), src, "app-provider", []string{"global"}); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("err = %v", err)
	}
}

type fakePartyHost struct {
	allocated []*adminv2.AllocatePartyRequest
	allocErr  error
	party     string
	hostedOn  []ledger.ConnectedSynchronizer
}

func (f *fakePartyHost) AllocateParty(_ context.Context, req *adminv2.AllocatePartyRequest) (*adminv2.AllocatePartyResponse, error) {
	f.allocated = append(f.allocated, req)
	if f.allocErr != nil {
		return nil, f.allocErr
	}
	return &adminv2.AllocatePartyResponse{PartyDetails: &adminv2.PartyDetails{Party: f.party}}, nil
}

func (f *fakePartyHost) ConnectedSynchronizersFor(context.Context, string) ([]ledger.ConnectedSynchronizer, error) {
	return f.hostedOn, nil
}

func TestHostPartyOn(t *testing.T) {
	host := &fakePartyHost{party: "bob::1220"}
	if err := hostPartyOn(context.Background(), host, "bob", "bob::1220", appSync); err != nil {
		t.Fatal(err)
	}
	if got := host.allocated[0]; got.GetPartyIdHint() != "bob" || got.GetSynchronizerId() != appSync.ID || got.GetUserId() != "" {
		t.Errorf("request = %v", got)
	}

	other := &fakePartyHost{party: "bob::9999"}
	if err := hostPartyOn(context.Background(), other, "bob", "bob::1220", appSync); err == nil || !strings.Contains(err.Error(), "instead of bob::1220") {
		t.Errorf("a different party id must fail: %v", err)
	}

	already := &fakePartyHost{allocErr: errors.New("party already exists"), hostedOn: []ledger.ConnectedSynchronizer{globalSync, appSync}}
	if err := hostPartyOn(context.Background(), already, "bob", "bob::1220", appSync); err != nil {
		t.Errorf("a party already hosted there is fine: %v", err)
	}

	missing := &fakePartyHost{allocErr: errors.New("permission denied"), hostedOn: []ledger.ConnectedSynchronizer{globalSync}}
	if err := hostPartyOn(context.Background(), missing, "bob", "bob::1220", appSync); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("err = %v", err)
	}
}
