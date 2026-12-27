package token

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type contractEventsLedger struct {
	created  map[string]*lapiv2.Created
	archived map[string]bool
	asked    []*lapiv2.GetEventsByContractIdRequest
}

func (l *contractEventsLedger) EventsByContractId(_ context.Context, req *lapiv2.GetEventsByContractIdRequest) (*lapiv2.GetEventsByContractIdResponse, error) {
	l.asked = append(l.asked, req)
	created, ok := l.created[req.GetContractId()]
	if !ok {
		return nil, errors.New("CONTRACT_EVENTS_NOT_FOUND")
	}
	resp := &lapiv2.GetEventsByContractIdResponse{Created: created}
	if l.archived[req.GetContractId()] {
		resp.Archived = &lapiv2.Archived{}
	}
	return resp, nil
}

func createdOn(cid, entity, synchronizer string, args *lapiv2.Record) *lapiv2.Created {
	return &lapiv2.Created{
		SynchronizerId: synchronizer,
		CreatedEvent: &lapiv2.CreatedEvent{
			ContractId:       cid,
			TemplateId:       &lapiv2.Identifier{PackageId: "pkg", ModuleName: "M", EntityName: entity},
			CreatedEventBlob: []byte("blob-" + cid),
			CreateArguments:  args,
		},
	}
}

func offerLocking(cids ...string) *lapiv2.Record {
	return recordValue([]field{
		{"transfer", recordValue([]field{
			{"inputHoldingCids", listValue(cids, contractIDValue)},
		})},
	}).GetRecord()
}

func TestTransferAcceptDisclosesTokenRulesLockedHoldingsAndAccountConfigs(t *testing.T) {
	senderLedger := &contractEventsLedger{created: map[string]*lapiv2.Created{
		"offer":    createdOn("offer", "TokenTransferOffer", "global", offerLocking("locked-1", "locked-2")),
		"locked-1": createdOn("locked-1", "Token", "global", nil),
		"locked-2": createdOn("locked-2", "Token", "app-synchronizer", nil),
		"config":   createdOn("config", "AccountConfig", "global", nil),
	}}
	rules := &lapiv2.DisclosedContract{ContractId: "rules"}

	got, err := transferAcceptDisclosures(context.Background(), rules, senderLedger, "sender::1220", "offer", []string{"config"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range got {
		ids = append(ids, d.GetContractId())
	}
	if want := []string{"rules", "locked-1", "locked-2", "config"}; !slices.Equal(ids, want) {
		t.Fatalf("disclosed %v, want %v", ids, want)
	}
	if d := got[2]; string(d.GetCreatedEventBlob()) != "blob-locked-2" || d.GetSynchronizerId() != "app-synchronizer" ||
		d.GetTemplateId().GetEntityName() != "Token" {
		t.Errorf("locked-2 disclosed as %+v", d)
	}
	for _, req := range senderLedger.asked {
		filters := req.GetEventFormat().GetFiltersByParty()
		wildcard := filters["sender::1220"].GetCumulative()[0].GetWildcardFilter()
		if len(filters) != 1 || !wildcard.GetIncludeCreatedEventBlob() {
			t.Errorf("read %s with filters %v, want the sender with created-event blobs", req.GetContractId(), filters)
		}
	}
}

func TestTransferAcceptDisclosuresFailWhenALockedHoldingIsGone(t *testing.T) {
	senderLedger := &contractEventsLedger{
		created: map[string]*lapiv2.Created{
			"offer":    createdOn("offer", "TokenTransferOffer", "global", offerLocking("locked-1")),
			"locked-1": createdOn("locked-1", "Token", "global", nil),
		},
		archived: map[string]bool{"locked-1": true},
	}
	_, err := transferAcceptDisclosures(context.Background(), &lapiv2.DisclosedContract{ContractId: "rules"},
		senderLedger, "sender::1220", "offer", nil)
	if err == nil || !strings.Contains(err.Error(), "contract locked-1 is archived") {
		t.Fatalf("err = %v, want the archived locked holding named", err)
	}
}

func TestTransferAcceptDisclosuresNeedTokenRules(t *testing.T) {
	_, err := transferAcceptDisclosures(context.Background(), nil, &contractEventsLedger{}, "sender::1220", "offer", nil)
	if err == nil || !strings.Contains(err.Error(), "no TokenRules") {
		t.Fatalf("err = %v, want a missing TokenRules error", err)
	}
}

func TestReadDisclosedNamesAnInvisibleContract(t *testing.T) {
	events := &contractEventsLedger{created: map[string]*lapiv2.Created{"hidden": {}}}
	_, _, err := readDisclosed(context.Background(), events, "receiver::1220", "hidden")
	if err == nil || !strings.Contains(err.Error(), "contract hidden is not visible to receiver::1220") {
		t.Fatalf("err = %v", err)
	}
}
