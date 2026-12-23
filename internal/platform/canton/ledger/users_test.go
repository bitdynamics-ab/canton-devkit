package ledger

import (
	"context"
	"net"
	"testing"

	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

type fakeUserServer struct {
	adminv2.UnimplementedUserManagementServiceServer
	adminv2.UnimplementedPartyManagementServiceServer

	users   map[string]*adminv2.User
	rights  map[string][]*adminv2.Right
	parties []*adminv2.PartyDetails
	asked   []string
}

func (f *fakeUserServer) GetParties(_ context.Context, req *adminv2.GetPartiesRequest) (*adminv2.GetPartiesResponse, error) {
	f.asked = req.GetParties()
	return &adminv2.GetPartiesResponse{PartyDetails: f.parties}, nil
}

func (f *fakeUserServer) GetUser(_ context.Context, req *adminv2.GetUserRequest) (*adminv2.GetUserResponse, error) {
	u, ok := f.users[req.GetUserId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "USER_NOT_FOUND")
	}
	return &adminv2.GetUserResponse{User: u}, nil
}

func (f *fakeUserServer) CreateUser(_ context.Context, req *adminv2.CreateUserRequest) (*adminv2.CreateUserResponse, error) {
	f.users[req.GetUser().GetId()] = req.GetUser()
	f.rights[req.GetUser().GetId()] = req.GetRights()
	return &adminv2.CreateUserResponse{User: req.GetUser()}, nil
}

func (f *fakeUserServer) GrantUserRights(_ context.Context, req *adminv2.GrantUserRightsRequest) (*adminv2.GrantUserRightsResponse, error) {
	var granted []*adminv2.Right
	for _, r := range req.GetRights() {
		held := false
		for _, h := range f.rights[req.GetUserId()] {
			held = held || proto.Equal(h, r)
		}
		if !held {
			granted = append(granted, r)
			f.rights[req.GetUserId()] = append(f.rights[req.GetUserId()], r)
		}
	}
	return &adminv2.GrantUserRightsResponse{NewlyGrantedRights: granted}, nil
}

func newUserTestClient(t *testing.T) (*Client, *fakeUserServer) {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	fake := &fakeUserServer{users: map[string]*adminv2.User{}, rights: map[string][]*adminv2.Right{}}
	adminv2.RegisterUserManagementServiceServer(srv, fake)
	adminv2.RegisterPartyManagementServiceServer(srv, fake)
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

func actAs(party string) *adminv2.Right {
	return &adminv2.Right{Kind: &adminv2.Right_CanActAs_{CanActAs: &adminv2.Right_CanActAs{Party: party}}}
}

func TestUsers_CreateGetGrant(t *testing.T) {
	c, fake := newUserTestClient(t)
	ctx := context.Background()

	if _, err := c.GetUser(ctx, "alice"); status.Code(err) != codes.NotFound {
		t.Fatalf("GetUser on a missing user: want NotFound through the wrapper, got %v", err)
	}
	if _, err := c.CreateUser(ctx, &adminv2.User{Id: "alice", PrimaryParty: "alice::ns"}, nil); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	u, err := c.GetUser(ctx, "alice")
	if err != nil || u.GetPrimaryParty() != "alice::ns" {
		t.Fatalf("GetUser = %v, %v; want primary party alice::ns", u, err)
	}
	granted, err := c.GrantUserRights(ctx, "alice", []*adminv2.Right{actAs("alice::ns")})
	if err != nil || len(granted) != 1 {
		t.Fatalf("first grant = %v, %v; want one newly granted right", granted, err)
	}
	granted, err = c.GrantUserRights(ctx, "alice", []*adminv2.Right{actAs("alice::ns")})
	if err != nil || len(granted) != 0 {
		t.Fatalf("second grant = %v, %v; want nothing newly granted", granted, err)
	}
	if granted, err := c.GrantUserRights(ctx, "alice", nil); err != nil || granted != nil {
		t.Fatalf("empty grant = %v, %v; want no call", granted, err)
	}
	if len(fake.rights["alice"]) != 1 {
		t.Fatalf("rights held = %v", fake.rights["alice"])
	}
}

func TestGetParties_PassesTheIDs(t *testing.T) {
	c, fake := newUserTestClient(t)
	fake.parties = []*adminv2.PartyDetails{{Party: "alice::ns", IsLocal: true}}
	got, err := c.GetParties(context.Background(), []string{"alice::ns"})
	if err != nil || len(got) != 1 || !got[0].GetIsLocal() {
		t.Fatalf("GetParties = %v, %v", got, err)
	}
	if len(fake.asked) != 1 || fake.asked[0] != "alice::ns" {
		t.Fatalf("asked for %v", fake.asked)
	}
}
