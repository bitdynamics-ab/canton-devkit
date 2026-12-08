package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeParticipant struct {
	lapiv2.UnimplementedStateServiceServer
	lapiv2.UnimplementedUpdateServiceServer
	adminv2.UnimplementedUserManagementServiceServer

	ledgerEnd int64
	parties   []string

	updates []*lapiv2.GetUpdatesResponse

	lastUpdatesReq *lapiv2.GetUpdatesRequest

	byID            map[string]*lapiv2.GetUpdateResponse
	lastUpdateByID  *lapiv2.GetUpdateByIdRequest
	updateByIDError error
}

func (f *fakeParticipant) GetLedgerEnd(_ context.Context, _ *lapiv2.GetLedgerEndRequest) (*lapiv2.GetLedgerEndResponse, error) {
	return &lapiv2.GetLedgerEndResponse{Offset: f.ledgerEnd}, nil
}

func (f *fakeParticipant) GetUpdateById(_ context.Context, req *lapiv2.GetUpdateByIdRequest) (*lapiv2.GetUpdateResponse, error) {
	f.lastUpdateByID = req
	if f.updateByIDError != nil {
		return nil, f.updateByIDError
	}
	if r, ok := f.byID[req.GetUpdateId()]; ok {
		return r, nil
	}
	return nil, status.Errorf(codes.NotFound, "no update %q", req.GetUpdateId())
}

func (f *fakeParticipant) ListUserRights(_ context.Context, _ *adminv2.ListUserRightsRequest) (*adminv2.ListUserRightsResponse, error) {
	rights := make([]*adminv2.Right, 0, len(f.parties))
	for _, p := range f.parties {
		rights = append(rights, &adminv2.Right{
			Kind: &adminv2.Right_CanActAs_{CanActAs: &adminv2.Right_CanActAs{Party: p}},
		})
	}
	return &adminv2.ListUserRightsResponse{Rights: rights}, nil
}

func (f *fakeParticipant) GetUpdates(req *lapiv2.GetUpdatesRequest, stream grpc.ServerStreamingServer[lapiv2.GetUpdatesResponse]) error {
	f.lastUpdatesReq = req
	for _, u := range f.updates {
		if err := stream.Send(u); err != nil {
			return err
		}
	}
	return nil
}

func startFakeParticipant(t *testing.T, fake *fakeParticipant) int {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	lapiv2.RegisterStateServiceServer(srv, fake)
	lapiv2.RegisterUpdateServiceServer(srv, fake)
	adminv2.RegisterUserManagementServiceServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().(*net.TCPAddr).Port
}

func seedInstanceWithCreds(t *testing.T, name string, ledgerPort int) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Ports = map[string]int{"participant_ledger_app-user": ledgerPort}
	s.Credentials = map[string]registry.Credential{
		"app-user": {Role: "app-user", User: "ledger-api-user", JWT: "test-jwt"},
	}
	s.Status = registry.StatusRunning
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func txUpdate(offset int64, updateID, contractID string) *lapiv2.GetUpdatesResponse {
	return &lapiv2.GetUpdatesResponse{
		Update: &lapiv2.GetUpdatesResponse_Transaction{
			Transaction: &lapiv2.Transaction{
				UpdateId:   updateID,
				Offset:     offset,
				RecordTime: timestamppb.New(time.Unix(offset, 0)),
				Events: []*lapiv2.Event{
					{Event: &lapiv2.Event_Created{Created: &lapiv2.CreatedEvent{
						ContractId:     contractID,
						TemplateId:     &lapiv2.Identifier{PackageId: "pkg", ModuleName: "Token", EntityName: "Holding"},
						WitnessParties: []string{"alice"},
					}}},
				},
			},
		},
	}
}

func TestMountTransactions_HappyPath_NewestFirst(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	fake := &fakeParticipant{
		ledgerEnd: 50,
		parties:   []string{"alice"},
		updates: []*lapiv2.GetUpdatesResponse{
			txUpdate(10, "tx-10", "c10"),
			txUpdate(20, "tx-20", "c20"),
			txUpdate(30, "tx-30", "c30"),
		},
	}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got["ledger_end"].(float64) != 50 {
		t.Errorf("ledger_end = %v, want 50", got["ledger_end"])
	}

	if _, ok := got["scanned_from"]; !ok {
		t.Error("response missing scanned_from")
	}
	if got["window_truncated"] != false {
		t.Errorf("window_truncated = %v, want false (small history drains to EOF)", got["window_truncated"])
	}

	txns, ok := got["transactions"].([]any)
	if !ok || len(txns) != 3 {
		t.Fatalf("transactions = %v, want 3", got["transactions"])
	}

	first := txns[0].(map[string]any)
	if first["offset"].(float64) != 30 {
		t.Errorf("first row offset = %v, want 30 (newest first)", first["offset"])
	}
	last := txns[2].(map[string]any)
	if last["offset"].(float64) != 10 {
		t.Errorf("last row offset = %v, want 10", last["offset"])
	}

	events, ok := first["events"].([]any)
	if !ok || len(events) != 1 {
		t.Fatalf("first row events = %v, want 1", first["events"])
	}
	ev := events[0].(map[string]any)
	if ev["kind"] != "create" {
		t.Errorf("event kind = %v, want create", ev["kind"])
	}
	if ev["contract_id"] != "c30" {
		t.Errorf("event contract_id = %v, want c30", ev["contract_id"])
	}
	if ev["template"] != "pkg:Token:Holding" {
		t.Errorf("event template = %v, want pkg:Token:Holding", ev["template"])
	}
}

func TestMountTransactions_HappyPath_NewestNWhenOverLimit(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())

	updates := make([]*lapiv2.GetUpdatesResponse, 0, 10)
	for i := int64(1); i <= 10; i++ {
		updates = append(updates, txUpdate(i, fmt.Sprintf("tx-%d", i), fmt.Sprintf("c%d", i)))
	}
	fake := &fakeParticipant{ledgerEnd: 10, parties: []string{"alice"}, updates: updates}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions?role=app-user&limit=3")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	txns := got["transactions"].([]any)
	if len(txns) != 3 {
		t.Fatalf("got %d rows, want 3 (limit)", len(txns))
	}

	wantOffsets := []float64{10, 9, 8}
	for i, w := range wantOffsets {
		off := txns[i].(map[string]any)["offset"].(float64)
		if off != w {
			t.Errorf("row %d offset = %v, want %v (newest-N, not oldest-N)", i, off, w)
		}
	}
}

func TestMountTransactions_WindowFlooredAtRecentOffset(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	const end = transactionsWindowSpan + 100
	fake := &fakeParticipant{
		ledgerEnd: end,
		parties:   []string{"alice"},
		updates:   []*lapiv2.GetUpdatesResponse{txUpdate(end-1, "tx-recent", "c-recent")},
	}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if sf := got["scanned_from"].(float64); sf != float64(end-transactionsWindowSpan) {
		t.Errorf("scanned_from = %v, want %d (recent floor, NOT 0)", sf, end-transactionsWindowSpan)
	}
}

func TestMountTransactions_HappyPath_NoPartyRights(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{ledgerEnd: 5, parties: nil}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if got := toStr(body["code"]); got != "EXPLORER_NEEDS_PARTY_JWT" {
		t.Errorf("code = %q, want EXPLORER_NEEDS_PARTY_JWT", got)
	}
}
