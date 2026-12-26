package ledger

import (
	"context"
	"maps"
	"net"
	"testing"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeUnaryServer struct {
	lapiv2.UnimplementedEventQueryServiceServer
	lapiv2.UnimplementedPackageServiceServer
	lapiv2.UnimplementedCommandSubmissionServiceServer
	lapiv2.UnimplementedCommandServiceServer
	lapiv2.UnimplementedVersionServiceServer
	adminv2.UnimplementedPartyManagementServiceServer
	adminv2.UnimplementedPackageManagementServiceServer

	packagesList     *lapiv2.ListPackagesResponse
	vetted           func(*lapiv2.ListVettedPackagesRequest) *lapiv2.ListVettedPackagesResponse
	apiVersion       *lapiv2.GetLedgerApiVersionResponse
	knownParties     *adminv2.ListKnownPartiesResponse
	participantId    *adminv2.GetParticipantIdResponse
	submitResp       *lapiv2.SubmitResponse
	eventsByContract *lapiv2.GetEventsByContractIdResponse
	getPackage       *lapiv2.GetPackageResponse
}

func (f *fakeUnaryServer) ListPackages(context.Context, *lapiv2.ListPackagesRequest) (*lapiv2.ListPackagesResponse, error) {
	return f.packagesList, nil
}
func (f *fakeUnaryServer) ListVettedPackages(_ context.Context, r *lapiv2.ListVettedPackagesRequest) (*lapiv2.ListVettedPackagesResponse, error) {
	return f.vetted(r), nil
}
func (f *fakeUnaryServer) GetPackage(context.Context, *lapiv2.GetPackageRequest) (*lapiv2.GetPackageResponse, error) {
	return f.getPackage, nil
}
func (f *fakeUnaryServer) GetEventsByContractId(context.Context, *lapiv2.GetEventsByContractIdRequest) (*lapiv2.GetEventsByContractIdResponse, error) {
	return f.eventsByContract, nil
}
func (f *fakeUnaryServer) Submit(context.Context, *lapiv2.SubmitRequest) (*lapiv2.SubmitResponse, error) {
	return f.submitResp, nil
}
func (f *fakeUnaryServer) GetLedgerApiVersion(context.Context, *lapiv2.GetLedgerApiVersionRequest) (*lapiv2.GetLedgerApiVersionResponse, error) {
	return f.apiVersion, nil
}
func (f *fakeUnaryServer) ListKnownParties(context.Context, *adminv2.ListKnownPartiesRequest) (*adminv2.ListKnownPartiesResponse, error) {
	return f.knownParties, nil
}
func (f *fakeUnaryServer) GetParticipantId(context.Context, *adminv2.GetParticipantIdRequest) (*adminv2.GetParticipantIdResponse, error) {
	return f.participantId, nil
}

func newUnaryTestClient(t *testing.T) (*Client, *fakeUnaryServer, func()) {
	t.Helper()

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	fake := &fakeUnaryServer{}
	lapiv2.RegisterEventQueryServiceServer(srv, fake)
	lapiv2.RegisterPackageServiceServer(srv, fake)
	lapiv2.RegisterCommandSubmissionServiceServer(srv, fake)
	lapiv2.RegisterCommandServiceServer(srv, fake)
	lapiv2.RegisterVersionServiceServer(srv, fake)
	adminv2.RegisterPartyManagementServiceServer(srv, fake)
	adminv2.RegisterPackageManagementServiceServer(srv, fake)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(lis) }()

	dialer := func(_ context.Context, _ string) (net.Conn, error) { return lis.Dial() }
	client, err := Dial(context.Background(), DialOptions{
		Endpoint: "passthrough:///bufnet",
		ExtraDialOptions: []grpc.DialOption{
			grpc.WithContextDialer(dialer),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		},
	})
	if err != nil {
		_ = lis.Close()
		srv.Stop()
		t.Fatalf("Dial: %v", err)
	}
	teardown := func() {
		_ = client.Close()
		srv.Stop()
		_ = lis.Close()
		select {
		case <-serveErr:
		case <-time.After(time.Second):
		}
	}
	return client, fake, teardown
}

func TestUnaries_RoundTrip(t *testing.T) {
	client, fake, teardown := newUnaryTestClient(t)
	defer teardown()

	fake.packagesList = &lapiv2.ListPackagesResponse{PackageIds: []string{"pkg-a", "pkg-b"}}
	fake.getPackage = &lapiv2.GetPackageResponse{HashFunction: 1}
	fake.eventsByContract = &lapiv2.GetEventsByContractIdResponse{}
	fake.submitResp = &lapiv2.SubmitResponse{}
	fake.apiVersion = &lapiv2.GetLedgerApiVersionResponse{Version: "v2.3.0-test"}
	fake.knownParties = &adminv2.ListKnownPartiesResponse{
		PartyDetails: []*adminv2.PartyDetails{{Party: "Alice"}, {Party: "Bob"}},
	}
	fake.participantId = &adminv2.GetParticipantIdResponse{ParticipantId: "participant::alice"}

	cases := []struct {
		name string
		run  func() error
	}{
		{"ListPackages", func() error {
			resp, err := client.ListPackages(context.Background())
			if err != nil {
				return err
			}
			if len(resp.GetPackageIds()) != 2 {
				t.Errorf("ListPackages: got %d ids, want 2", len(resp.GetPackageIds()))
			}
			return nil
		}},
		{"GetPackage", func() error {
			resp, err := client.GetPackage(context.Background(), "pkg-a")
			if err != nil {
				return err
			}
			if resp.GetHashFunction() != 1 {
				t.Errorf("GetPackage: got hash %v, want 1", resp.GetHashFunction())
			}
			return nil
		}},
		{"EventsByContractId", func() error {
			_, err := client.EventsByContractId(context.Background(), &lapiv2.GetEventsByContractIdRequest{ContractId: "cid-1"})
			return err
		}},
		{"Submit", func() error {
			_, err := client.Submit(context.Background(), &lapiv2.SubmitRequest{})
			return err
		}},
		{"LedgerApiVersion", func() error {
			resp, err := client.LedgerApiVersion(context.Background())
			if err != nil {
				return err
			}
			if resp.GetVersion() != "v2.3.0-test" {
				t.Errorf("LedgerApiVersion: got %q, want v2.3.0-test", resp.GetVersion())
			}
			return nil
		}},
		{"ListKnownParties", func() error {
			resp, err := client.ListKnownParties(context.Background())
			if err != nil {
				return err
			}
			if len(resp.GetPartyDetails()) != 2 {
				t.Errorf("ListKnownParties: got %d parties, want 2", len(resp.GetPartyDetails()))
			}
			return nil
		}},
		{"GetParticipantId", func() error {
			resp, err := client.GetParticipantId(context.Background())
			if err != nil {
				return err
			}
			if resp.GetParticipantId() != "participant::alice" {
				t.Errorf("GetParticipantId: got %q", resp.GetParticipantId())
			}
			return nil
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.run(); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		})
	}
}

func TestVettedPackages(t *testing.T) {
	client, fake, stop := newUnaryTestClient(t)
	defer stop()
	fake.participantId = &adminv2.GetParticipantIdResponse{ParticipantId: "participant::self"}
	later, earlier := timestamppb.New(time.Now().Add(time.Hour)), timestamppb.New(time.Now().Add(-time.Hour))
	page := func(next string, packages ...*lapiv2.VettedPackage) *lapiv2.ListVettedPackagesResponse {
		return &lapiv2.ListVettedPackagesResponse{
			VettedPackages: []*lapiv2.VettedPackages{{Packages: packages}}, NextPageToken: next,
		}
	}
	fake.vetted = func(r *lapiv2.ListVettedPackagesRequest) *lapiv2.ListVettedPackagesResponse {
		if ids := r.GetTopologyStateFilter().GetParticipantIds(); len(ids) != 1 || ids[0] != "participant::self" {
			t.Errorf("asked about participants %v", ids)
		}
		if r.GetPageToken() == "" {
			return page("more", &lapiv2.VettedPackage{PackageId: "a"},
				&lapiv2.VettedPackage{PackageId: "not-yet", ValidFromInclusive: later})
		}
		return page("", &lapiv2.VettedPackage{PackageId: "b", ValidFromInclusive: earlier, ValidUntilExclusive: later},
			&lapiv2.VettedPackage{PackageId: "expired", ValidUntilExclusive: earlier})
	}
	got, err := client.VettedPackages(context.Background())
	if want := map[string]bool{"a": true, "b": true}; err != nil || !maps.Equal(got, want) {
		t.Errorf("vetted = %v, %v; want %v", got, err, want)
	}
}
