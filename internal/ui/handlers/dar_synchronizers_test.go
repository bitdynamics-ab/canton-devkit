package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
)

type vettingDARStub struct {
	darPackageStub
	vetMu   sync.Mutex
	vetReqs []*adminproto.VetDarRequest
}

func (s *vettingDARStub) VetDar(_ context.Context, req *adminproto.VetDarRequest) (*adminproto.VetDarResponse, error) {
	s.vetMu.Lock()
	defer s.vetMu.Unlock()
	s.vetReqs = append(s.vetReqs, req)
	return &adminproto.VetDarResponse{}, nil
}

type connectedOnly []ledger.ConnectedSynchronizer

func (c connectedOnly) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::1220"}, nil
}

func (c connectedOnly) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return c, nil
}

func (c connectedOnly) ListVettedPackages(context.Context, ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	return nil, nil
}

func withUploadLedger(t *testing.T, connected ...ledger.ConnectedSynchronizer) {
	t.Helper()
	prev := darUploadLedger
	darUploadLedger = func(context.Context, *registry.State, string) (darops.LedgerReader, func() error, error) {
		return connectedOnly(connected), func() error { return nil }, nil
	}
	t.Cleanup(func() { darUploadLedger = prev })
}

func startVettingDARStub(t *testing.T, stub *vettingDARStub) int {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	adminproto.RegisterPackageServiceServer(srv, stub)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().(*net.TCPAddr).Port
}

func postDARWithSynchronizers(t *testing.T, url string, synchronizers []string) []struct {
	OK            bool     `json:"ok"`
	Synchronizers []string `json:"synchronizers"`
	Error         string   `json:"error"`
} {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("roles", "app-provider")
	for _, s := range synchronizers {
		_ = mw.WriteField("synchronizers", s)
	}
	fw, _ := mw.CreateFormFile("file", "app.dar")
	_, _ = fw.Write([]byte("dar-bytes"))
	_ = mw.Close()
	resp, err := http.Post(url, mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got struct {
		Results []struct {
			OK            bool     `json:"ok"`
			Synchronizers []string `json:"synchronizers"`
			Error         string   `json:"error"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d decode %v", resp.StatusCode, err)
	}
	return got.Results
}

func TestDARUpload_SynchronizerTargets(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	global := ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	app := ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"}
	withUploadLedger(t, app, global)

	cases := []struct {
		name       string
		refs       []string
		uploadSync string
		vetSyncs   []string
		want       []string
		wantErr    string
	}{
		{name: "default", uploadSync: app.ID, vetSyncs: []string{global.ID}, want: []string{"app-synchronizer", "global"}},
		{name: "chosen", refs: []string{"global"}, uploadSync: global.ID, want: []string{"global"}},
		{name: "unknown", refs: []string{"other"}, wantErr: "unknown synchronizer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &vettingDARStub{darPackageStub: darPackageStub{darIDs: []string{"main-app"}}}
			seedDARInstance(t, "demo", map[string]int{"app-provider": startVettingDARStub(t, stub)})
			srv, _ := darMux(t)
			results := postDARWithSynchronizers(t, srv.URL+"/api/instances/demo/dar", tc.refs)
			if len(results) != 1 {
				t.Fatalf("results = %+v", results)
			}
			if tc.wantErr != "" {
				if results[0].OK || !strings.Contains(results[0].Error, tc.wantErr) || stub.uploadCount() != 0 {
					t.Errorf("result %+v uploads %d", results[0], stub.uploadCount())
				}
				return
			}
			if !results[0].OK || !reflect.DeepEqual(results[0].Synchronizers, tc.want) {
				t.Errorf("result = %+v", results[0])
			}
			if got := stub.uploadReqs[0].GetSynchronizerId(); got != tc.uploadSync {
				t.Errorf("upload synchronizer = %q", got)
			}
			var vetted []string
			for _, v := range stub.vetReqs {
				vetted = append(vetted, v.GetSynchronizerId())
			}
			if !reflect.DeepEqual(vetted, tc.vetSyncs) {
				t.Errorf("vetted on %v", vetted)
			}
		})
	}
}
