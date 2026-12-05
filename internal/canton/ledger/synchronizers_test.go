package ledger

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

type fakeSyncServer struct {
	lapiv2.UnimplementedStateServiceServer
	lapiv2.UnimplementedPackageServiceServer
	adminv2.UnimplementedPartyManagementServiceServer
	adminv2.UnimplementedPackageManagementServiceServer

	connectedReqs []*lapiv2.GetConnectedSynchronizersRequest
	connected     []*lapiv2.GetConnectedSynchronizersResponse_ConnectedSynchronizer
	vettedReqs    []*lapiv2.ListVettedPackagesRequest
	vettedPages   map[string]*lapiv2.ListVettedPackagesResponse
	updateReqs    []*adminv2.UpdateVettedPackagesRequest
}

func (f *fakeSyncServer) GetConnectedSynchronizers(_ context.Context, req *lapiv2.GetConnectedSynchronizersRequest) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	f.connectedReqs = append(f.connectedReqs, req)
	return &lapiv2.GetConnectedSynchronizersResponse{ConnectedSynchronizers: f.connected}, nil
}

func (f *fakeSyncServer) GetParticipantId(context.Context, *adminv2.GetParticipantIdRequest) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "PAR::provider::1220"}, nil
}

func (f *fakeSyncServer) ListVettedPackages(_ context.Context, req *lapiv2.ListVettedPackagesRequest) (*lapiv2.ListVettedPackagesResponse, error) {
	f.vettedReqs = append(f.vettedReqs, req)
	return f.vettedPages[req.GetPageToken()], nil
}

func (f *fakeSyncServer) UpdateVettedPackages(_ context.Context, req *adminv2.UpdateVettedPackagesRequest) (*adminv2.UpdateVettedPackagesResponse, error) {
	f.updateReqs = append(f.updateReqs, req)
	return &adminv2.UpdateVettedPackagesResponse{}, nil
}

func newSyncTestClient(t *testing.T) (*Client, *fakeSyncServer) {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	fake := &fakeSyncServer{}
	lapiv2.RegisterStateServiceServer(srv, fake)
	lapiv2.RegisterPackageServiceServer(srv, fake)
	adminv2.RegisterPartyManagementServiceServer(srv, fake)
	adminv2.RegisterPackageManagementServiceServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	client, err := Dial(context.Background(), DialOptions{
		Endpoint: "passthrough:///bufnet",
		ExtraDialOptions: []grpc.DialOption{
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		},
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		srv.Stop()
		_ = lis.Close()
	})
	return client, fake
}

func TestConnectedSynchronizers(t *testing.T) {
	client, fake := newSyncTestClient(t)
	fake.connected = []*lapiv2.GetConnectedSynchronizersResponse_ConnectedSynchronizer{
		{SynchronizerAlias: "global", SynchronizerId: "global-domain::1220a", Permission: lapiv2.ParticipantPermission_PARTICIPANT_PERMISSION_SUBMISSION},
		{SynchronizerAlias: "app-synchronizer", SynchronizerId: "app-synchronizer::1220b", Permission: lapiv2.ParticipantPermission_PARTICIPANT_PERMISSION_SUBMISSION},
	}
	want := []ConnectedSynchronizer{
		{Alias: "app-synchronizer", ID: "app-synchronizer::1220b", Permission: lapiv2.ParticipantPermission_PARTICIPANT_PERMISSION_SUBMISSION},
		{Alias: "global", ID: "global-domain::1220a", Permission: lapiv2.ParticipantPermission_PARTICIPANT_PERMISSION_SUBMISSION},
	}

	got, err := client.ConnectedSynchronizersFor(context.Background(), "alice::1220")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("For = %+v, %v", got, err)
	}
	all, err := client.ConnectedSynchronizersAll(context.Background())
	if err != nil || !reflect.DeepEqual(all, want) {
		t.Fatalf("All = %+v, %v", all, err)
	}
	if fake.connectedReqs[0].GetParty() != "alice::1220" || fake.connectedReqs[0].GetParticipantId() != "" {
		t.Errorf("party request = %v", fake.connectedReqs[0])
	}
	if fake.connectedReqs[1].GetParty() != "" || fake.connectedReqs[1].GetParticipantId() != "PAR::provider::1220" {
		t.Errorf("participant request = %v", fake.connectedReqs[1])
	}
}

func TestResolveSynchronizer(t *testing.T) {
	connected := []ConnectedSynchronizer{
		{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"},
		{Alias: "global", ID: "global-domain::1220a"},
	}
	for ref, wantID := range map[string]string{
		"global":                  "global-domain::1220a",
		"app-synchronizer":        "app-synchronizer::1220b",
		"global-domain::1220a":    "global-domain::1220a",
		"app-synchronizer::1220b": "app-synchronizer::1220b",
	} {
		got, err := ResolveSynchronizer(connected, ref)
		if err != nil || got.ID != wantID {
			t.Errorf("ResolveSynchronizer(%q) = %+v, %v", ref, got, err)
		}
	}
	_, err := ResolveSynchronizer(connected, "other")
	if !errors.Is(err, ErrUnknownSynchronizer) || !strings.Contains(err.Error(), "app-synchronizer, global") {
		t.Errorf("unknown ref error = %v", err)
	}
	_, err = ResolveSynchronizer(nil, "global")
	if !errors.Is(err, ErrUnknownSynchronizer) || !strings.Contains(err.Error(), "not connected to any synchronizer") {
		t.Errorf("no-connection error = %v", err)
	}
}

func TestListVettedPackagesFollowsPagesAndFilters(t *testing.T) {
	client, fake := newSyncTestClient(t)
	fake.vettedPages = map[string]*lapiv2.ListVettedPackagesResponse{
		"": {
			VettedPackages: []*lapiv2.VettedPackages{{ParticipantId: "p1", SynchronizerId: "s1"}},
			NextPageToken:  "page-2",
		},
		"page-2": {
			VettedPackages: []*lapiv2.VettedPackages{{ParticipantId: "p1", SynchronizerId: "s2"}},
		},
	}
	got, err := client.ListVettedPackages(context.Background(), VettedPackagesFilter{
		PackageIDs:      []string{"pkg-a"},
		SynchronizerIDs: []string{"s1", "s2"},
	})
	if err != nil {
		t.Fatalf("ListVettedPackages: %v", err)
	}
	if len(got) != 2 || got[0].GetSynchronizerId() != "s1" || got[1].GetSynchronizerId() != "s2" {
		t.Errorf("got %v", got)
	}
	if len(fake.vettedReqs) != 2 || fake.vettedReqs[1].GetPageToken() != "page-2" {
		t.Fatalf("requests = %v", fake.vettedReqs)
	}
	first := fake.vettedReqs[0]
	if first.GetPageSize() != vettedPackagesPageSize ||
		!reflect.DeepEqual(first.GetPackageMetadataFilter().GetPackageIds(), []string{"pkg-a"}) ||
		!reflect.DeepEqual(first.GetTopologyStateFilter().GetSynchronizerIds(), []string{"s1", "s2"}) ||
		first.GetTopologyStateFilter().GetParticipantIds() != nil {
		t.Errorf("first request = %v", first)
	}
}

func TestListVettedPackagesWithoutFiltersSendsNone(t *testing.T) {
	client, fake := newSyncTestClient(t)
	fake.vettedPages = map[string]*lapiv2.ListVettedPackagesResponse{"": {}}
	if _, err := client.ListVettedPackages(context.Background(), VettedPackagesFilter{}); err != nil {
		t.Fatal(err)
	}
	if fake.vettedReqs[0].GetPackageMetadataFilter() != nil || fake.vettedReqs[0].GetTopologyStateFilter() != nil {
		t.Errorf("request = %v", fake.vettedReqs[0])
	}
}

func TestListVettedPackagesStopsOnARepeatedPageToken(t *testing.T) {
	client, fake := newSyncTestClient(t)
	fake.vettedPages = map[string]*lapiv2.ListVettedPackagesResponse{
		"":     {NextPageToken: "loop"},
		"loop": {NextPageToken: "loop"},
	}
	if _, err := client.ListVettedPackages(context.Background(), VettedPackagesFilter{}); err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("err = %v", err)
	}
}

func TestUpdateVettedPackages(t *testing.T) {
	client, fake := newSyncTestClient(t)
	_, err := client.UpdateVettedPackages(context.Background(), VettingUpdate{
		SynchronizerID: "app-synchronizer::1220b",
		DryRun:         true,
		Vet:            []string{"pkg-a", "pkg-b"},
		Unvet:          []string{"pkg-old"},
	})
	if err != nil {
		t.Fatalf("UpdateVettedPackages: %v", err)
	}
	want := &adminv2.UpdateVettedPackagesRequest{
		SynchronizerId: "app-synchronizer::1220b",
		DryRun:         true,
		Changes: []*adminv2.VettedPackagesChange{
			{Operation: &adminv2.VettedPackagesChange_Vet_{Vet: &adminv2.VettedPackagesChange_Vet{
				Packages: []*adminv2.VettedPackagesRef{{PackageId: "pkg-a"}, {PackageId: "pkg-b"}},
			}}},
			{Operation: &adminv2.VettedPackagesChange_Unvet_{Unvet: &adminv2.VettedPackagesChange_Unvet{
				Packages: []*adminv2.VettedPackagesRef{{PackageId: "pkg-old"}},
			}}},
		},
	}
	if len(fake.updateReqs) != 1 || !proto.Equal(fake.updateReqs[0], want) {
		t.Errorf("request = %v", fake.updateReqs)
	}
	if _, err := client.UpdateVettedPackages(context.Background(), VettingUpdate{SynchronizerID: "s"}); err == nil {
		t.Error("an update without packages must be refused before the call")
	}
	if len(fake.updateReqs) != 1 {
		t.Errorf("empty update reached the participant")
	}
}
