package token

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakePartyHost struct {
	connected []string
	unread    error
	hosted    []string
	refuse    map[string]error
	asked     []string
}

func synchronizers(aliases []string) *lapiv2.GetConnectedSynchronizersResponse {
	out := &lapiv2.GetConnectedSynchronizersResponse{}
	for _, alias := range aliases {
		out.ConnectedSynchronizers = append(out.ConnectedSynchronizers, &connectedSynchronizer{SynchronizerAlias: alias, SynchronizerId: alias + "::id"})
	}
	return out
}

func (f *fakePartyHost) ParticipantSynchronizers(context.Context) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	if f.unread != nil {
		return nil, f.unread
	}
	return synchronizers(f.connected), nil
}

func (f *fakePartyHost) ConnectedSynchronizers(context.Context, string) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	return synchronizers(f.hosted), nil
}

func (f *fakePartyHost) AllocateParty(_ context.Context, req *adminv2.AllocatePartyRequest) (*adminv2.AllocatePartyResponse, error) {
	alias := strings.TrimSuffix(req.GetSynchronizerId(), "::id")
	f.asked = append(f.asked, alias)
	if alias == "" {
		if len(f.connected) != 1 {
			return nil, status.Error(codes.FailedPrecondition, "PARTY_ALLOCATION_CANNOT_DETERMINE_SYNCHRONIZER(9,0): Cannot determine the synchronizer on which to allocate party dave")
		}
		alias = f.connected[0]
	}
	if err := f.refuse[alias]; err != nil {
		return nil, err
	}
	if slices.Contains(f.hosted, alias) {
		return nil, status.Error(codes.InvalidArgument, "INVALID_ARGUMENT(8,0): The submitted request has invalid arguments: Party already exists: party dave::ns is already allocated on this node")
	}
	f.hosted = append(f.hosted, alias)
	return &adminv2.AllocatePartyResponse{PartyDetails: &adminv2.PartyDetails{Party: req.GetPartyIdHint() + "::ns", IsLocal: true}}, nil
}

func (f *fakePartyHost) ListKnownParties(context.Context) (*adminv2.ListKnownPartiesResponse, error) {
	out := &adminv2.ListKnownPartiesResponse{PartyDetails: []*adminv2.PartyDetails{{Party: "dave::elsewhere"}}}
	if len(f.hosted) > 0 {
		out.PartyDetails = append(out.PartyDetails, &adminv2.PartyDetails{Party: "dave::ns", IsLocal: true})
	}
	return out, nil
}

func TestAddParty(t *testing.T) {
	refused := errors.New("refused")
	for name, tc := range map[string]struct {
		host   fakePartyHost
		asked  []string
		hosted []string
		err    string
	}{
		"one synchronizer":                  {fakePartyHost{connected: []string{"global"}}, []string{"global"}, []string{"global"}, ""},
		"global comes first":                {fakePartyHost{connected: []string{"app", "settlement", "global"}}, []string{"global", "app", "settlement"}, []string{"global", "app", "settlement"}, ""},
		"adds what is missing":              {fakePartyHost{connected: []string{"settlement", "global"}, hosted: []string{"settlement"}}, []string{"global", "settlement"}, []string{"settlement", "global"}, ""},
		"already on both":                   {fakePartyHost{connected: []string{"settlement", "global"}, hosted: []string{"global", "settlement"}}, []string{"global", "settlement"}, []string{"global", "settlement"}, ""},
		"one refuses":                       {fakePartyHost{connected: []string{"settlement", "global"}, refuse: map[string]error{"settlement": refused}}, []string{"global", "settlement"}, []string{"global"}, `allocate party "dave" on settlement: refused`},
		"cannot be read, one of them":       {fakePartyHost{connected: []string{"global"}, unread: errors.New("no permission")}, []string{""}, []string{"global"}, ""},
		"cannot be read, several":           {fakePartyHost{connected: []string{"global", "settlement"}, unread: errors.New("no permission")}, []string{""}, nil, "no permission"},
		"cannot be read, on one of several": {fakePartyHost{connected: []string{"global", "settlement"}, hosted: []string{"settlement"}, unread: errors.New("no permission")}, []string{""}, []string{"settlement"}, "no permission"},
		"cannot be read, exists already":    {fakePartyHost{connected: []string{"global"}, hosted: []string{"global"}, unread: errors.New("no permission")}, []string{""}, []string{"global"}, ""},
	} {
		party, isLocal, err := addParty(context.Background(), &tc.host, "dave")
		if !slices.Equal(tc.host.asked, tc.asked) || !slices.Equal(tc.host.hosted, tc.hosted) {
			t.Errorf("%s: asked %v, hosted on %v", name, tc.host.asked, tc.host.hosted)
		}
		if tc.err == "" && (err != nil || party != "dave::ns" || !isLocal) || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %q, local %v, %v", name, party, isLocal, err)
		}
	}
}
