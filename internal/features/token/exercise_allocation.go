package token

import (
	"context"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func exerciseAllocationFactoryOnLedger(
	ctx context.Context,
	client *ledger.Client,
	actAs []string,
	tokenRulesCID string,
	accountConfigCIDs []string,
	args registry.AllocationFactoryChoiceArgs,
	disclosed []*lapiv2.DisclosedContract,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	choiceArg := testTokenAllocateFactoryArg(args, tokenRulesCID, accountConfigCIDs)

	pkg, mod, entity := splitInterfaceID(AllocationFactoryInterfaceV2)
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId:     &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				ContractId:     tokenRulesCID,
				Choice:         "AllocationFactory_Allocate",
				ChoiceArgument: choiceArg,
			},
		},
	}
	return submitAllocation(ctx, client, actAs, []*lapiv2.Command{exercise}, disclosed)
}

func testTokenAllocateFactoryArg(args registry.AllocationFactoryChoiceArgs, tokenRulesCID string, accountConfigCIDs []string) *lapiv2.Value {
	return recordValue([]field{
		{"settlement", buildSettlementInfoRecord(args.Settlement)},
		{"allocation", buildAllocationSpecRecord(args.Allocation)},
		{"requestedAt", timestampValue(args.RequestedAt)},
		{"inputHoldingCids", listValue(args.InputHoldingCids, contractIDValue)},
		{"extraArgs", buildTestTokenExtraArgs(tokenRulesCID, accountConfigCIDs)},
		{"actors", listValue(args.Actors, partyValue)},
	})
}

func exerciseAllocationChoice(
	ctx context.Context,
	client *ledger.Client,
	actAs []string,
	allocationID string,
	choice string,
	actors []string,
	tokenRulesCID string,
	accountConfigCIDs []string,
	disclosed []*lapiv2.DisclosedContract,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	choiceArg := testTokenAllocationChoiceArg(actors, tokenRulesCID, accountConfigCIDs)
	pkg, mod, entity := splitInterfaceID(AllocationInterfaceV2)
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId:     &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				ContractId:     allocationID,
				Choice:         choice,
				ChoiceArgument: choiceArg,
			},
		},
	}
	return submitAllocation(ctx, client, actAs, []*lapiv2.Command{exercise}, disclosed)
}

func testTokenAllocationChoiceArg(actors []string, tokenRulesCID string, accountConfigCIDs []string) *lapiv2.Value {
	return recordValue([]field{
		{"actors", listValue(actors, partyValue)},
		{"extraArgs", buildTestTokenExtraArgs(tokenRulesCID, accountConfigCIDs)},
	})
}

func submitAllocation(
	ctx context.Context,
	client *ledger.Client,
	actAs []string,
	commands []*lapiv2.Command,
	disclosed []*lapiv2.DisclosedContract,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	cmdID, err := newCommandID()
	if err != nil {
		return nil, fmt.Errorf("generate command id: %w", err)
	}
	req := &lapiv2.SubmitAndWaitForTransactionRequest{
		Commands: &lapiv2.Commands{
			UserId:             exerciseUserID,
			CommandId:          cmdID,
			ActAs:              actAs,
			Commands:           commands,
			DisclosedContracts: disclosed,
		},
		TransactionFormat: allocationTxFormat(actAs[0]),
	}
	return client.SubmitAndWaitForTransaction(ctx, req)
}

func allocationTxFormat(party string) *lapiv2.TransactionFormat {
	return &lapiv2.TransactionFormat{
		TransactionShape: lapiv2.TransactionShape_TRANSACTION_SHAPE_ACS_DELTA,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{
				party: {Cumulative: []*lapiv2.CumulativeFilter{
					interfaceFilterEntry(AllocationInterfaceV2),
					interfaceFilterEntry(AllocationInstructionInterfaceV2),
				}},
			},
			Verbose: false,
		},
	}
}

func findCreatedAllocationID(resp *lapiv2.SubmitAndWaitForTransactionResponse) (string, bool, bool) {
	tx := resp.GetTransaction()
	if tx == nil {
		return "", false, false
	}
	var pendingID string
	for _, ev := range tx.GetEvents() {
		created := ev.GetCreated()
		if created == nil {
			continue
		}
		for _, iv := range created.GetInterfaceViews() {
			id := iv.GetInterfaceId()
			if id == nil {
				continue
			}
			switch id.GetEntityName() {
			case "Allocation":
				return created.GetContractId(), true, true
			case "AllocationInstruction":
				pendingID = created.GetContractId()
			}
		}
	}
	if pendingID != "" {
		return pendingID, false, true
	}
	return "", false, false
}
