package ledger

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestMountTransactions_FilterParamsBuildByPartyFilter(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{
		ledgerEnd: 50,
		parties:   nil,
		updates:   []*lapiv2.GetUpdatesResponse{txUpdate(20, "tx-20", "c20")},
	}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL +
		"/api/instances/dev/transactions?role=app-user&party=alice,bob&template=Token:Holding")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (explicit party should bypass JWT rights)", resp.StatusCode)
	}

	ef := fake.lastUpdatesReq.GetUpdateFormat().GetIncludeTransactions().GetEventFormat()
	if ef == nil {
		t.Fatal("no EventFormat built")
	}
	byParty := ef.GetFiltersByParty()
	if _, ok := byParty["alice"]; !ok {
		t.Errorf("FiltersByParty missing alice: %v", byParty)
	}
	if _, ok := byParty["bob"]; !ok {
		t.Errorf("FiltersByParty missing bob: %v", byParty)
	}

	cum := byParty["alice"].GetCumulative()
	if len(cum) == 0 || cum[0].GetTemplateFilter() == nil {
		t.Errorf("alice filter has no template cumulative filter: %v", cum)
	}
	if got := cum[0].GetTemplateFilter().GetTemplateId().GetEntityName(); got != "Holding" {
		t.Errorf("template entity = %q, want Holding", got)
	}
}

func TestMountTransactions_TemplateOnlyResolvesParties(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{
		ledgerEnd: 50,
		parties:   []string{"alice"},
		updates:   []*lapiv2.GetUpdatesResponse{txUpdate(20, "tx-20", "c20")},
	}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL +
		"/api/instances/dev/transactions?role=app-user&template=splice-amulet:Splice.Amulet:Amulet")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (template-only must resolve JWT parties)", resp.StatusCode)
	}

	ef := fake.lastUpdatesReq.GetUpdateFormat().GetIncludeTransactions().GetEventFormat()
	if ef == nil {
		t.Fatal("no EventFormat built")
	}
	if ef.GetFiltersForAnyParty() != nil {
		t.Errorf("template-only must NOT use the any-party wildcard: %v", ef.GetFiltersForAnyParty())
	}
	f, ok := ef.GetFiltersByParty()["alice"]
	if !ok {
		t.Fatalf("FiltersByParty missing resolved party alice: %v", ef.GetFiltersByParty())
	}
	cum := f.GetCumulative()
	if len(cum) == 0 || cum[0].GetTemplateFilter() == nil {
		t.Fatalf("alice filter has no template cumulative filter: %v", cum)
	}
	if got := cum[0].GetTemplateFilter().GetTemplateId().GetPackageId(); got != "#splice-amulet" {
		t.Errorf("PackageId = %q, want #splice-amulet (LF-v2 package-name reference)", got)
	}
}

func TestMountTransactions_FromToWindow(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{
		ledgerEnd: 9000,
		parties:   []string{"alice"},
		updates:   []*lapiv2.GetUpdatesResponse{txUpdate(150, "tx-150", "c150")},
	}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL +
		"/api/instances/dev/transactions?role=app-user&from=100&to=200")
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
	if sf := got["scanned_from"].(float64); sf != 100 {
		t.Errorf("scanned_from = %v, want 100 (explicit --from)", sf)
	}

	if be := fake.lastUpdatesReq.GetBeginExclusive(); be != 100 {
		t.Errorf("BeginExclusive = %d, want 100", be)
	}
	if ei := fake.lastUpdatesReq.GetEndInclusive(); ei != 200 {
		t.Errorf("EndInclusive = %d, want 200", ei)
	}
}

func TestMountTransactions_BadFromTo400(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstanceWithCreds(t, "dev", 1)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions?role=app-user&from=notanumber")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestMountTransactions_FromGreaterThanTo400(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{ledgerEnd: 9000, parties: []string{"alice"}}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions?role=app-user&from=500&to=100")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (from must be <= to)", resp.StatusCode)
	}
}

func replayUpdate(updateID string, offset int64) *lapiv2.GetUpdateResponse {
	return &lapiv2.GetUpdateResponse{
		Update: &lapiv2.GetUpdateResponse_Transaction{
			Transaction: &lapiv2.Transaction{
				UpdateId:    updateID,
				Offset:      offset,
				WorkflowId:  "wf-1",
				EffectiveAt: timestamppb.New(time.Unix(offset, 0)),
				Events: []*lapiv2.Event{
					{Event: &lapiv2.Event_Created{Created: &lapiv2.CreatedEvent{
						NodeId:      0,
						ContractId:  "c-created",
						TemplateId:  &lapiv2.Identifier{PackageId: "pkg", ModuleName: "Token", EntityName: "Holding"},
						Signatories: []string{"alice"},
					}}},
					{Event: &lapiv2.Event_Exercised{Exercised: &lapiv2.ExercisedEvent{
						NodeId:        1,
						ContractId:    "c-exercised",
						TemplateId:    &lapiv2.Identifier{PackageId: "pkg", ModuleName: "Token", EntityName: "Holding"},
						Choice:        "Transfer",
						Consuming:     true,
						ActingParties: []string{"alice"},
					}}},
				},
			},
		},
	}
}

func TestMountTxReplay_HappyPath(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{
		ledgerEnd: 50,
		parties:   nil,
		byID:      map[string]*lapiv2.GetUpdateResponse{"tx-42": replayUpdate("tx-42", 42)},
	}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL +
		"/api/instances/dev/transactions/tx-42/replay?role=app-user&party=alice")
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
	if got["update_id"] != "tx-42" {
		t.Errorf("update_id = %v, want tx-42", got["update_id"])
	}
	if got["offset"].(float64) != 42 {
		t.Errorf("offset = %v, want 42", got["offset"])
	}
	events, ok := got["events"].([]any)
	if !ok || len(events) != 2 {
		t.Fatalf("events = %v, want 2", got["events"])
	}
	created := events[0].(map[string]any)
	if created["kind"] != "created" {
		t.Errorf("event[0] kind = %v, want created", created["kind"])
	}
	exercised := events[1].(map[string]any)
	if exercised["kind"] != "exercised" {
		t.Errorf("event[1] kind = %v, want exercised", exercised["kind"])
	}
	if exercised["choice"] != "Transfer" {
		t.Errorf("exercised choice = %v, want Transfer", exercised["choice"])
	}
	if exercised["consuming"] != true {
		t.Errorf("exercised consuming = %v, want true", exercised["consuming"])
	}
	if exercised["node_id"].(float64) != 1 {
		t.Errorf("exercised node_id = %v, want 1", exercised["node_id"])
	}

	shape := fake.lastUpdateByID.GetUpdateFormat().GetIncludeTransactions().GetTransactionShape()
	if shape != lapiv2.TransactionShape_TRANSACTION_SHAPE_LEDGER_EFFECTS {
		t.Errorf("replay shape = %v, want LEDGER_EFFECTS", shape)
	}

	byParty := fake.lastUpdateByID.GetUpdateFormat().GetIncludeTransactions().GetEventFormat().GetFiltersByParty()
	if _, ok := byParty["alice"]; !ok {
		t.Errorf("replay EventFormat missing alice: %v", byParty)
	}
}

func TestMountTxReplay_NotFound(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{ledgerEnd: 50, parties: []string{"alice"}, byID: map[string]*lapiv2.GetUpdateResponse{}}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions/missing/replay?role=app-user")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	body := readErrBody(t, resp)
	if got := toStr(body["code"]); got != httpjson.ErrCodeNotFound {
		t.Errorf("code = %q, want %s", got, httpjson.ErrCodeNotFound)
	}
}

func TestMountTxReplay_NoPartyRights(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fake := &fakeParticipant{ledgerEnd: 50, parties: nil}
	port := startFakeParticipant(t, fake)
	seedInstanceWithCreds(t, "dev", port)
	srv := contractsTxMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/dev/transactions/tx-1/replay?role=app-user")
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
