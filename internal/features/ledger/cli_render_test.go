package ledger

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
)

func txnUpdate(updateID string, offset int64, contractID string) *lapiv2.GetUpdatesResponse {
	return &lapiv2.GetUpdatesResponse{
		Update: &lapiv2.GetUpdatesResponse_Transaction{
			Transaction: &lapiv2.Transaction{
				UpdateId:    updateID,
				Offset:      offset,
				EffectiveAt: timestamppb.Now(),
				Events: []*lapiv2.Event{
					{Event: &lapiv2.Event_Created{Created: &lapiv2.CreatedEvent{
						ContractId: contractID,
						TemplateId: &lapiv2.Identifier{PackageId: "pkg", ModuleName: "Token", EntityName: "Holding"},
					}}},
				},
			},
		},
	}
}

func feedUpdates(updates ...*lapiv2.GetUpdatesResponse) <-chan ledger.StreamItem[*lapiv2.GetUpdatesResponse] {
	ch := make(chan ledger.StreamItem[*lapiv2.GetUpdatesResponse], len(updates))
	for _, u := range updates {
		ch <- ledger.StreamItem[*lapiv2.GetUpdatesResponse]{Value: u}
	}
	close(ch)
	return ch
}

func TestRenderUpdateStream_PrintsPerEventDetail(t *testing.T) {
	var out bytes.Buffer
	stream := feedUpdates(txnUpdate("tx-1", 120, "00deadbeefcontractid"))

	if err := renderUpdateStream(&out, "dev", nil, "text", stream, 0); err != nil {
		t.Fatalf("renderUpdateStream: %v", err)
	}
	got := out.String()

	if !strings.Contains(got, "offset=120") {
		t.Errorf("missing transaction header; got:\n%s", got)
	}

	if !strings.Contains(got, "created") {
		t.Errorf("missing create-event line; got:\n%s", got)
	}
	if !strings.Contains(got, "Token:Holding") {
		t.Errorf("missing template id on event line; got:\n%s", got)
	}
}

func TestRenderUpdateStream_JSONIncludesEvents(t *testing.T) {
	var out bytes.Buffer
	stream := feedUpdates(txnUpdate("tx-1", 7, "cid-1"))

	if err := renderUpdateStream(&out, "dev", nil, "json", stream, 0); err != nil {
		t.Fatalf("renderUpdateStream: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid NDJSON line: %v\n%s", err, out.String())
	}
	events, ok := got["events"].([]any)
	if !ok || len(events) != 1 {
		t.Fatalf("events = %v, want 1 entry", got["events"])
	}
	ev := events[0].(map[string]any)
	if ev["kind"] != "created" {
		t.Errorf("event kind = %v, want created", ev["kind"])
	}
}

func TestRenderUpdateList_NewestFirstAndScannedWindow(t *testing.T) {
	var out bytes.Buffer

	stream := feedUpdates(
		txnUpdate("tx-10", 10, "c10"),
		txnUpdate("tx-20", 20, "c20"),
		txnUpdate("tx-30", 30, "c30"),
		txnUpdate("tx-40", 40, "c40"),
		txnUpdate("tx-50", 50, "c50"),
	)

	if err := renderUpdateList(&out, "dev", nil, "text", stream, 2, 5, 50); err != nil {
		t.Fatalf("renderUpdateList: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "offset=50") || !strings.Contains(got, "offset=40") {
		t.Errorf("expected the newest two (40,50); got:\n%s", got)
	}
	if strings.Contains(got, "offset=10") || strings.Contains(got, "offset=30") {
		t.Errorf("did not expect the older rows; got:\n%s", got)
	}

	if strings.Index(got, "offset=50") > strings.Index(got, "offset=40") {
		t.Errorf("rows not newest-first; got:\n%s", got)
	}

	if !strings.Contains(got, "scanned offsets (5, 50]") {
		t.Errorf("missing scanned-window footer; got:\n%s", got)
	}
}

func TestRenderUpdateList_EmptyShowsScannedWindow(t *testing.T) {
	var out bytes.Buffer
	stream := feedUpdates()
	if err := renderUpdateList(&out, "dev", nil, "text", stream, 50, 100, 200); err != nil {
		t.Fatalf("renderUpdateList: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "no matching transactions in scanned offsets (100, 200]") {
		t.Errorf("empty result should report the scanned window; got:\n%s", got)
	}
}

func TestRenderUpdateList_JSONShape(t *testing.T) {
	var out bytes.Buffer
	stream := feedUpdates(txnUpdate("tx-1", 50, "c1"))
	if err := renderUpdateList(&out, "dev", nil, "json", stream, 10, 5, 50); err != nil {
		t.Fatalf("renderUpdateList: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if got["scanned_from"].(float64) != 5 || got["scanned_to"].(float64) != 50 {
		t.Errorf("scanned window = %v..%v, want 5..50", got["scanned_from"], got["scanned_to"])
	}
	txns, ok := got["transactions"].([]any)
	if !ok || len(txns) != 1 {
		t.Fatalf("transactions = %v, want 1", got["transactions"])
	}
}

func TestRenderACSStream_JSONReportsSharedSchemaVersion(t *testing.T) {
	stream := make(chan ledger.StreamItem[*lapiv2.GetActiveContractsResponse])
	close(stream)
	var out bytes.Buffer
	if err := renderACSStream(&out, "dev", nil, nil, 9, "json", stream); err != nil {
		t.Fatalf("renderACSStream: %v", err)
	}
	var got apitypes.ContractsListResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if got.SchemaVersion != apitypes.SchemaVersion {
		t.Errorf("schema_version = %d, want %d", got.SchemaVersion, apitypes.SchemaVersion)
	}
}

func TestRenderUpdates_JSONReportsSharedSchemaVersion(t *testing.T) {
	var streamed, listed bytes.Buffer
	if err := renderUpdateStream(&streamed, "dev", nil, "json", feedUpdates(txnUpdate("tx-1", 7, "c1")), 0); err != nil {
		t.Fatalf("renderUpdateStream: %v", err)
	}
	if err := renderUpdateList(&listed, "dev", nil, "json", feedUpdates(txnUpdate("tx-1", 50, "c1")), 10, 5, 50); err != nil {
		t.Fatalf("renderUpdateList: %v", err)
	}
	for name, out := range map[string]*bytes.Buffer{"tx stream": &streamed, "tx list": &listed} {
		var got struct {
			SchemaVersion int `json:"schema_version"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("%s: invalid JSON: %v\n%s", name, err, out.String())
		}
		if got.SchemaVersion != apitypes.SchemaVersion {
			t.Errorf("%s: schema_version = %d, want %d", name, got.SchemaVersion, apitypes.SchemaVersion)
		}
	}
}
