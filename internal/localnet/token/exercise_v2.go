package token

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

const exerciseUserID = "ledger-api-user"

func exerciseV2TransferFactory(
	ctx context.Context,
	client *ledger.Client,
	actAs string,
	factoryID string,
	transferArgs registry.TransferArgs,
	factoryResp *registry.TransferFactoryResponse,
	gen Generation,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	extraArgs, err := buildExtraArgsRecord(factoryResp.ChoiceContextData(), registry.Metadata{Values: map[string]string{}})
	if err != nil {
		return nil, fmt.Errorf("build extraArgs: %w", err)
	}
	var choiceArg *lapiv2.Value
	if gen == genV1 {
		choiceArg = recordValue([]field{
			{"expectedAdmin", partyValue(transferArgs.InstrumentID.Admin)},
			{"transfer", buildTransferRecord(transferArgs, gen)},
			{"extraArgs", extraArgs},
		})
	} else {
		choiceArg = recordValue([]field{
			{"transfer", buildTransferRecord(transferArgs, gen)},
			{"actors", listValue([]string{actAs}, partyValue)},
			{"extraArgs", extraArgs},
		})
	}

	disclosed, err := disclosedContractsToProto(factoryResp.DisclosedContractsList())
	if err != nil {
		return nil, fmt.Errorf("convert disclosed contracts: %w", err)
	}

	pkg, mod, entity := splitInterfaceID(transferFactoryInterface(gen))
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId: &lapiv2.Identifier{
					PackageId:  pkg,
					ModuleName: mod,
					EntityName: entity,
				},
				ContractId:     factoryID,
				Choice:         "TransferFactory_Transfer",
				ChoiceArgument: choiceArg,
			},
		},
	}
	return submitExercise(ctx, client, actAs, []*lapiv2.Command{exercise}, disclosed, gen)
}

func exerciseV2AcceptInstruction(
	ctx context.Context,
	client *ledger.Client,
	actAs string,
	instructionID string,
	ctxResp *registry.ChoiceContextResponse,
	gen Generation,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	extraArgs, err := buildExtraArgsRecord(ctxResp.ChoiceContextData, registry.Metadata{Values: map[string]string{}})
	if err != nil {
		return nil, fmt.Errorf("build extraArgs: %w", err)
	}
	var choiceArg *lapiv2.Value
	if gen == genV1 {
		choiceArg = recordValue([]field{
			{"extraArgs", extraArgs},
		})
	} else {
		choiceArg = recordValue([]field{
			{"actors", listValue([]string{actAs}, partyValue)},
			{"extraArgs", extraArgs},
		})
	}

	disclosed, err := disclosedContractsToProto(ctxResp.DisclosedContracts)
	if err != nil {
		return nil, fmt.Errorf("convert disclosed contracts: %w", err)
	}

	pkg, mod, entity := splitInterfaceID(transferInstructionInterface(gen))
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId: &lapiv2.Identifier{
					PackageId:  pkg,
					ModuleName: mod,
					EntityName: entity,
				},
				ContractId:     instructionID,
				Choice:         "TransferInstruction_Accept",
				ChoiceArgument: choiceArg,
			},
		},
	}
	return submitExercise(ctx, client, actAs, []*lapiv2.Command{exercise}, disclosed, gen)
}

func submitExercise(
	ctx context.Context,
	client *ledger.Client,
	actAs string,
	commands []*lapiv2.Command,
	disclosed []*lapiv2.DisclosedContract,
	gen Generation,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	cmdID, err := newCommandID()
	if err != nil {
		return nil, fmt.Errorf("generate command id: %w", err)
	}
	req := &lapiv2.SubmitAndWaitForTransactionRequest{
		Commands: &lapiv2.Commands{
			UserId:             exerciseUserID,
			CommandId:          cmdID,
			ActAs:              []string{actAs},
			Commands:           commands,
			DisclosedContracts: disclosed,
		},
		TransactionFormat: transferInstructionTxFormat(actAs, gen),
	}
	subCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return client.SubmitAndWaitForTransaction(subCtx, req)
}

func transferInstructionTxFormat(actAs string, gen Generation) *lapiv2.TransactionFormat {
	pkg, mod, entity := splitInterfaceID(transferInstructionInterface(gen))
	return &lapiv2.TransactionFormat{
		TransactionShape: lapiv2.TransactionShape_TRANSACTION_SHAPE_ACS_DELTA,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{
				actAs: {
					Cumulative: []*lapiv2.CumulativeFilter{{
						IdentifierFilter: &lapiv2.CumulativeFilter_InterfaceFilter{
							InterfaceFilter: &lapiv2.InterfaceFilter{
								InterfaceId: &lapiv2.Identifier{
									PackageId:  pkg,
									ModuleName: mod,
									EntityName: entity,
								},
								IncludeInterfaceView: true,
							},
						},
					}},
				},
			},
			Verbose: false,
		},
	}
}

func splitInterfaceID(qual string) (pkg, module, entity string) {
	q := strings.TrimPrefix(qual, "#")
	parts := strings.Split(q, ":")
	switch len(parts) {
	case 3:
		return "#" + parts[0], parts[1], parts[2]
	case 2:
		return "", parts[0], parts[1]
	}
	return "", "", ""
}

func newCommandID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "canton-devkit-" + hex.EncodeToString(b[:]), nil
}
