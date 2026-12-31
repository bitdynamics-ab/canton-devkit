package dar

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type validatorStub struct {
	darPackageStub
	lapiv2.UnimplementedStateServiceServer
	adminv2.UnimplementedPartyManagementServiceServer

	connected []string
	refuse    string
	vetted    chan string
}

func (v *validatorStub) GetParticipantId(context.Context, *adminv2.GetParticipantIdRequest) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::1"}, nil
}

func (v *validatorStub) GetConnectedSynchronizers(context.Context, *lapiv2.GetConnectedSynchronizersRequest) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	out := &lapiv2.GetConnectedSynchronizersResponse{}
	for _, id := range v.connected {
		out.ConnectedSynchronizers = append(out.ConnectedSynchronizers, &lapiv2.GetConnectedSynchronizersResponse_ConnectedSynchronizer{SynchronizerAlias: id, SynchronizerId: id})
	}
	return out, nil
}

func (v *validatorStub) VetDar(_ context.Context, req *adminproto.VetDarRequest) (*adminproto.VetDarResponse, error) {
	if req.GetSynchronizerId() == v.refuse {
		return nil, status.Error(codes.Unavailable, "sequencer is down")
	}
	v.vetted <- req.GetSynchronizerId()
	return &adminproto.VetDarResponse{}, nil
}

func validatorOnTwoSynchronizers(t *testing.T) (*validatorStub, *httptest.Server) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	v := &validatorStub{connected: []string{"global", "settlement"}, vetted: make(chan string, 10)}
	v.darIDs = []string{"id-1", "id-2"}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	adminproto.RegisterPackageServiceServer(server, v)
	lapiv2.RegisterStateServiceServer(server, v)
	adminv2.RegisterPartyManagementServiceServer(server, v)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	port := lis.Addr().(*net.TCPAddr).Port
	seedDARInstance(t, "demo", map[string]int{"app-user": port})
	state, err := registry.Read("demo")
	if err != nil {
		t.Fatal(err)
	}
	state.Ports["participant_ledger_app-user"] = port
	if err := registry.Write(state); err != nil {
		t.Fatal(err)
	}
	srv, _ := darMux(t)
	return v, srv
}

func TestDARUpload_ReportsDARsThatOneSynchronizerRefused(t *testing.T) {
	v, srv := validatorOnTwoSynchronizers(t)
	v.refuse = "settlement"
	body, contentType := darUploadBody(t, []string{"app-user"}, "app.dar", []byte("payload"))
	resp, err := http.Post(srv.URL+"/api/instances/demo/dar", contentType, body)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got types.DARUploadResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || len(got.Results) != 1 {
		t.Fatalf("results = %+v, %v", got.Results, err)
	}
	r := got.Results[0]
	if r.OK || got.TotalUploaded != 0 || !slices.Equal(r.DarIDs, v.darIDs) || !strings.Contains(r.Error, "on settlement: ") || !strings.Contains(r.Error, "sequencer is down") {
		t.Errorf("result = %+v, total %d", r, got.TotalUploaded)
	}
}

func TestDARVettingToggle_WorksWhileAnotherOperationHoldsTheInstance(t *testing.T) {
	v, srv := validatorOnTwoSynchronizers(t)
	release, err := registry.Lock("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	resp, err := http.Post(srv.URL+"/api/instances/demo/dar/"+strings.Repeat("a", 64)+"/vetting/app-user", "application/json", strings.NewReader(`{"vetted":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || len(v.vetted) != 2 {
		t.Errorf("HTTP %d after vetting on %d synchronizers", resp.StatusCode, len(v.vetted))
	}
}

func TestDARVettingToggle_UnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := darMux(t)
	resp, err := http.Post(srv.URL+"/api/instances/ghost/dar/"+strings.Repeat("a", 64)+"/vetting/app-user", "application/json", strings.NewReader(`{"vetted":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("HTTP %d, want 404", resp.StatusCode)
	}
}
