package token

import (
	"context"
	"errors"
	"testing"

	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestDropPhantomAliases_RemovesBareAliasGrants(t *testing.T) {
	aliases := map[string]struct{}{"issuer": {}, "app-user": {}}
	in := []string{
		"issuer",
		"issuer::1220abc",
		"app-user",
		"app_user::1220def",
		"carol",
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

func TestRunPartyNew_RejectsInvalidAlias(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	for _, bad := range []string{"", "1bob", "-bob", "bob::x", "Bob"} {
		_, err := RunPartyNew(context.Background(), registryDeps(), PartyOptions{Instance: "demo", Alias: bad})
		if !errors.Is(err, ErrAliasInvalid) {
			t.Errorf("alias %q: want ErrAliasInvalid, got %v", bad, err)
		}
	}
}

func TestRunPartyNew_RejectsDuplicateAlias(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	s, _ := registry.Read("demo")
	s.Parties = map[string]registry.PartyRef{"bob": {Alias: "bob", PartyID: "bob::1"}}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	_, err := RunPartyNew(context.Background(), registryDeps(), PartyOptions{Instance: "demo", Alias: "bob"})
	if !errors.Is(err, ErrAliasInUse) {
		t.Errorf("want ErrAliasInUse, got %v", err)
	}
}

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
	got, err := RunPartyList(context.Background(), registryDeps(), PartyOptions{Instance: "demo"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 || got[0].Alias != "alice" || got[1].Alias != "carol" {
		t.Errorf("not sorted by alias: %+v", got)
	}
}

func TestRunPartyRemove(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo")
	s, _ := registry.Read("demo")
	s.Parties = map[string]registry.PartyRef{"bob": {Alias: "bob", PartyID: "bob::1"}}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if err := RunPartyRemove(registryDeps(), "demo", "bob"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	s2, _ := registry.Read("demo")
	if _, ok := s2.Parties["bob"]; ok {
		t.Error("alias bob still present after remove")
	}
	if err := RunPartyRemove(registryDeps(), "demo", "ghost"); !errors.Is(err, ErrAliasUnknown) {
		t.Errorf("want ErrAliasUnknown, got %v", err)
	}
}

type synchronizerLedger struct {
	fakeLedger
	all      []ledger.ConnectedSynchronizer
	allErr   error
	forParty map[string][]ledger.ConnectedSynchronizer
}

func (l *synchronizerLedger) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return l.all, l.allErr
}

func (l *synchronizerLedger) ConnectedSynchronizersFor(_ context.Context, party string) ([]ledger.ConnectedSynchronizer, error) {
	return l.forParty[party], nil
}

func TestPartySynchronizer(t *testing.T) {
	bank := ledger.ConnectedSynchronizer{Alias: "bank", ID: "bank::1220b"}
	global := ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	localParty := fakeLedger{ListKnownPartiesFn: func(context.Context) (*adminv2.ListKnownPartiesResponse, error) {
		return &adminv2.ListKnownPartiesResponse{PartyDetails: []*adminv2.PartyDetails{{Party: "app_provider_1::1220", IsLocal: true}}}, nil
	}}
	for _, tc := range []struct {
		name string
		src  *synchronizerLedger
		want string
	}{
		{"prefers global over the first by name", &synchronizerLedger{all: []ledger.ConnectedSynchronizer{bank, global}}, global.ID},
		{"takes the first without global", &synchronizerLedger{all: []ledger.ConnectedSynchronizer{bank}}, bank.ID},
		{"leaves the choice to the participant when nothing is connected", &synchronizerLedger{}, ""},
		{"asks for a local party when the participant cannot be listed", &synchronizerLedger{
			fakeLedger: localParty,
			allErr:     errors.New("participant_id not supported"),
			forParty:   map[string][]ledger.ConnectedSynchronizer{"app_provider_1::1220": {bank, global}},
		}, global.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := partySynchronizer(context.Background(), tc.src, "app-provider"); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
