package token

import (
	"context"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type batchResult struct {
	UpdateID string              `json:"update_id"`
	Actions  []batchActionResult `json:"actions"`
	OK       bool                `json:"ok"`
}

type batchActionResult struct {
	Kind   string `json:"kind"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

type batchAction struct {
	Kind  string
	Value *lapiv2.Value
}

type scopedHoldings struct {
	Admin       string
	Account     registry.Account
	Instrument  string
	HoldingCIDs []string
}

func ensureBatchingUtility(ctx context.Context, client *ledger.Client, user string) (string, error) {
	cid, err := findBatchingUtility(ctx, client, user)
	if err != nil {
		return "", fmt.Errorf("look up BatchingUtility: %w", err)
	}
	if cid != "" {
		return cid, nil
	}
	return createBatchingUtility(ctx, client, user)
}

func findBatchingUtility(ctx context.Context, client *ledger.Client, user string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return "", fmt.Errorf("ledger end: %w", err)
	}
	pkg, mod, entity := splitInterfaceID(BatchingUtilityTemplateV2)
	req := ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{
				user: {Cumulative: []*lapiv2.CumulativeFilter{{
					IdentifierFilter: &lapiv2.CumulativeFilter_TemplateFilter{
						TemplateFilter: &lapiv2.TemplateFilter{
							TemplateId: &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
						},
					},
				}}},
			},
		},
	}
	stream, err := client.ActiveContracts(ctx, req)
	if err != nil {
		return "", fmt.Errorf("query BatchingUtility: %w", err)
	}
	for item := range stream {
		if item.Err != nil {
			return "", item.Err
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		if ce := entry.ActiveContract.GetCreatedEvent(); ce != nil {
			return ce.GetContractId(), nil
		}
	}
	return "", nil
}

func createBatchingUtility(ctx context.Context, client *ledger.Client, user string) (string, error) {
	pkgID, err := resolvePackageID(ctx, client, "splice-util-token-standard-wallet")
	if err != nil {
		return "", err
	}
	_, mod, entity := splitInterfaceID(BatchingUtilityTemplateV2)
	create := &lapiv2.Command{
		Command: &lapiv2.Command_Create{
			Create: &lapiv2.CreateCommand{
				TemplateId: &lapiv2.Identifier{PackageId: pkgID, ModuleName: mod, EntityName: entity},
				CreateArguments: &lapiv2.Record{Fields: []*lapiv2.RecordField{
					{Label: "user", Value: partyValue(user)},
				}},
			},
		},
	}
	resp, err := submitForTransaction(ctx, client, user, []*lapiv2.Command{create}, nil,
		createdContractFormat(user, ""))
	if err != nil {
		return "", fmt.Errorf("create BatchingUtility: %w", err)
	}
	cid := firstCreatedOfTemplate(resp, "BatchingUtility")
	if cid == "" {
		return "", fmt.Errorf("BatchingUtility created but contract id not found")
	}
	return cid, nil
}

func executeBatch(
	ctx context.Context,
	client *ledger.Client,
	user string,
	actAs []string,
	inputHoldings []scopedHoldings,
	actions []batchAction,
	archiveAfterExecution bool,
) (batchResult, error) {
	utilCID, err := ensureBatchingUtility(ctx, client, user)
	if err != nil {
		return batchResult{}, err
	}

	actionValues := make([]*lapiv2.Value, len(actions))
	for i, a := range actions {
		actionValues[i] = a.Value
	}
	choiceArg := recordValue([]field{
		{"inputHoldingMap", buildHoldingMapValue(inputHoldings)},
		{"actions", &lapiv2.Value{Sum: &lapiv2.Value_List{List: &lapiv2.List{Elements: actionValues}}}},
		{"archiveAfterExecution", boolValue(archiveAfterExecution)},
	})
	pkg, mod, entity := splitInterfaceID(BatchingUtilityTemplateV2)
	cmd := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId:     &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				ContractId:     utilCID,
				Choice:         BatchingUtilityExecuteBatchChoiceV2,
				ChoiceArgument: choiceArg,
			},
		},
	}
	resp, err := submitForTransactionMulti(ctx, client, dedupParties(append(append([]string{}, actAs...), user)),
		[]*lapiv2.Command{cmd}, nil, ledgerEffectsFormat(actAs))
	if err != nil {
		return batchResult{}, fmt.Errorf("exercise %s: %w", BatchingUtilityExecuteBatchChoiceV2, err)
	}
	return parseBatchResult(resp, actions), nil
}

func parseBatchResult(resp *lapiv2.SubmitAndWaitForTransactionResponse, actions []batchAction) batchResult {
	tx := resp.GetTransaction()
	res := batchResult{UpdateID: tx.GetUpdateId(), OK: true}

	var resultRec *lapiv2.Record
	for _, ev := range tx.GetEvents() {
		ex := ev.GetExercised()
		if ex == nil || ex.GetChoice() != BatchingUtilityExecuteBatchChoiceV2 {
			continue
		}
		resultRec = recordOf(ex.GetExerciseResult())
		break
	}

	results := actionResultsList(resultRec)
	for i, a := range actions {
		row := batchActionResult{Kind: a.Kind, OK: true}
		if results != nil && i >= len(results) {
			row.Detail = "no result element returned for this action"
		}
		res.Actions = append(res.Actions, row)
	}
	return res
}

func actionResultsList(rec *lapiv2.Record) []*lapiv2.Value {
	if rec == nil {
		return nil
	}
	for _, f := range rec.Fields {
		if f.Label != "actionResults" {
			continue
		}
		if l := f.Value.GetList(); l != nil {
			return l.GetElements()
		}
	}
	return nil
}

func ledgerEffectsFormat(actAs []string) *lapiv2.TransactionFormat {
	party := ""
	if len(actAs) > 0 {
		party = actAs[0]
	}
	return &lapiv2.TransactionFormat{
		TransactionShape: lapiv2.TransactionShape_TRANSACTION_SHAPE_LEDGER_EFFECTS,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{
				party: {Cumulative: []*lapiv2.CumulativeFilter{{
					IdentifierFilter: &lapiv2.CumulativeFilter_WildcardFilter{
						WildcardFilter: &lapiv2.WildcardFilter{},
					},
				}}},
			},
			Verbose: true,
		},
	}
}

func buildHoldingMapValue(in []scopedHoldings) *lapiv2.Value {
	entries := make([]genMapEntry, 0, len(in))
	for _, sh := range in {
		cids := listValue(sh.HoldingCIDs, contractIDValue)
		holdingTextMap := &lapiv2.Value{Sum: &lapiv2.Value_TextMap{TextMap: &lapiv2.TextMap{
			Entries: []*lapiv2.TextMap_Entry{{Key: sh.Instrument, Value: cids}},
		}}}
		entries = append(entries, genMapEntry{
			key:   buildScopedAccountRecord(sh.Admin, sh.Account),
			value: holdingTextMap,
		})
	}
	return recordValue([]field{
		{"byAdminAndAccount", genMapValue(entries)},
	})
}

func buildScopedAccountRecord(admin string, account registry.Account) *lapiv2.Value {
	return recordValue([]field{
		{"admin", partyValue(admin)},
		{"account", buildAccountRecord(account)},
	})
}

func buildChoiceCallRecord(cid string, arg *lapiv2.Value) *lapiv2.Value {
	return recordValue([]field{
		{"cid", contractIDValue(cid)},
		{"arg", arg},
	})
}

func tsaTransferFactoryTransferV2(factoryCID string, arg *lapiv2.Value) batchAction {
	return batchAction{
		Kind:  "transfer_v2",
		Value: variantValue("TSA_TransferFactory_TransferV2", buildChoiceCallRecord(factoryCID, arg)),
	}
}

func tsaTransferInstructionAcceptV2(instructionCID string, arg *lapiv2.Value) batchAction {
	return batchAction{
		Kind:  "transfer_accept_v2",
		Value: variantValue("TSA_TransferInstruction_AcceptV2", buildChoiceCallRecord(instructionCID, arg)),
	}
}
