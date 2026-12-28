package token

import (
	"context"
	"fmt"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type contractEventReader interface {
	EventsByContractId(ctx context.Context, req *lapiv2.GetEventsByContractIdRequest) (*lapiv2.GetEventsByContractIdResponse, error)
}

func readDisclosed(ctx context.Context, c contractEventReader, reader, cid string) (*lapiv2.DisclosedContract, *lapiv2.Record, error) {
	resp, err := c.EventsByContractId(ctx, &lapiv2.GetEventsByContractIdRequest{
		ContractId: cid,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{reader: {Cumulative: []*lapiv2.CumulativeFilter{{
				IdentifierFilter: &lapiv2.CumulativeFilter_WildcardFilter{
					WildcardFilter: &lapiv2.WildcardFilter{IncludeCreatedEventBlob: true},
				},
			}}}},
			Verbose: true,
		},
	})
	if err != nil {
		return nil, nil, err
	}
	if resp.GetArchived() != nil {
		return nil, nil, fmt.Errorf("contract %s is archived", cid)
	}
	created := resp.GetCreated()
	ce := created.GetCreatedEvent()
	if ce == nil {
		return nil, nil, fmt.Errorf("contract %s is not visible to %s", cid, reader)
	}
	return &lapiv2.DisclosedContract{
		TemplateId:       ce.GetTemplateId(),
		ContractId:       ce.GetContractId(),
		CreatedEventBlob: ce.GetCreatedEventBlob(),
		SynchronizerId:   created.GetSynchronizerId(),
	}, ce.GetCreateArguments(), nil
}

func discloseWithRules(
	ctx context.Context,
	tokenRules *lapiv2.DisclosedContract,
	ownerLedger contractEventReader,
	owner string,
	cids []string,
) ([]*lapiv2.DisclosedContract, error) {
	if tokenRules == nil {
		return nil, fmt.Errorf("the issuer's validator returned no TokenRules to disclose")
	}
	out := []*lapiv2.DisclosedContract{tokenRules}
	for _, cid := range cids {
		disc, _, err := readDisclosed(ctx, ownerLedger, owner, cid)
		if err != nil {
			return nil, fmt.Errorf("read contract %s as %s: %w", cid, owner, err)
		}
		out = append(out, disc)
	}
	return out, nil
}

func transferAcceptDisclosures(
	ctx context.Context,
	tokenRules *lapiv2.DisclosedContract,
	senderLedger contractEventReader,
	sender, instructionID string,
	accountConfigCIDs []string,
) ([]*lapiv2.DisclosedContract, error) {
	_, offer, err := readDisclosed(ctx, senderLedger, sender, instructionID)
	if err != nil {
		return nil, fmt.Errorf("read transfer instruction %s as %s: %w", instructionID, sender, err)
	}
	return discloseWithRules(ctx, tokenRules, senderLedger, sender, append(offerInputHoldings(offer), accountConfigCIDs...))
}

func offerInputHoldings(offer *lapiv2.Record) []string {
	for _, f := range offer.GetFields() {
		if f.GetLabel() != "transfer" {
			continue
		}
		for _, tf := range recordOf(f.GetValue()).GetFields() {
			if tf.GetLabel() != "inputHoldingCids" {
				continue
			}
			var cids []string
			for _, el := range tf.GetValue().GetList().GetElements() {
				if cid := el.GetContractId(); cid != "" {
					cids = append(cids, cid)
				}
			}
			return cids
		}
	}
	return nil
}
