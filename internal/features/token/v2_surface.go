package token

const (
	HoldingInterfaceV2 = "#splice-api-token-holding-v2:Splice.Api.Token.HoldingV2:Holding"

	HoldingInterfaceV1 = "#splice-api-token-holding-v1:Splice.Api.Token.HoldingV1:Holding"

	TransferFactoryInterfaceV2 = "#splice-api-token-transfer-instruction-v2:Splice.Api.Token.TransferInstructionV2:TransferFactory"

	TransferInstructionInterfaceV2 = "#splice-api-token-transfer-instruction-v2:Splice.Api.Token.TransferInstructionV2:TransferInstruction"

	TransferFactoryInterfaceV1 = "#splice-api-token-transfer-instruction-v1:Splice.Api.Token.TransferInstructionV1:TransferFactory"

	TransferInstructionInterfaceV1 = "#splice-api-token-transfer-instruction-v1:Splice.Api.Token.TransferInstructionV1:TransferInstruction"

	EventLogInterfaceV2 = "#splice-api-token-transfer-events-v2:Splice.Api.Token.TransferEventsV2:EventLog"

	AllocationInterfaceV2 = "#splice-api-token-allocation-v2:Splice.Api.Token.AllocationV2:Allocation"

	SettlementFactoryInterfaceV2 = "#splice-api-token-allocation-v2:Splice.Api.Token.AllocationV2:SettlementFactory"

	AllocationFactoryInterfaceV2 = "#splice-api-token-allocation-instruction-v2:Splice.Api.Token.AllocationInstructionV2:AllocationFactory"

	AllocationInstructionInterfaceV2 = "#splice-api-token-allocation-instruction-v2:Splice.Api.Token.AllocationInstructionV2:AllocationInstruction"

	AllocationRequestInterfaceV2 = "#splice-api-token-allocation-request-v2:Splice.Api.Token.AllocationRequestV2:AllocationRequest"

	BatchingUtilityTemplateV2 = "#splice-util-token-standard-wallet:Splice.Util.Token.Wallet.BatchingUtilityV2:BatchingUtility"

	BatchingUtilityExecuteBatchChoiceV2 = "BatchingUtility_ExecuteBatch"
)

func transferFactoryInterface(gen Generation) string {
	if gen == genV1 {
		return TransferFactoryInterfaceV1
	}
	return TransferFactoryInterfaceV2
}

func transferInstructionInterface(gen Generation) string {
	if gen == genV1 {
		return TransferInstructionInterfaceV1
	}
	return TransferInstructionInterfaceV2
}

func transferInstructionModule(gen Generation) string {
	if gen == genV1 {
		return "Splice.Api.Token.TransferInstructionV1"
	}
	return "Splice.Api.Token.TransferInstructionV2"
}

func registryVersionSeg(gen Generation) string {
	if gen == genV1 {
		return "v1"
	}
	return "v2"
}

const (
	AllocationFactoryPathV2             = "/registry/allocation-instruction/v2/allocation-factory"
	AllocationInstructionAcceptPathV2   = "/registry/allocation-instruction/v2/{allocationInstructionId}/choice-contexts/accept"
	AllocationInstructionWithdrawPathV2 = "/registry/allocation-instruction/v2/{allocationInstructionId}/choice-contexts/withdraw"
	SettlementFactoryPathV2             = "/registry/allocation/v2/settlement-factory"
)

const (
	TestTokenV2RulesTemplate = "Splice.Testing.Tokens.TestTokenV2:TokenRules"

	TestTokenV2OfferMintChoice = "TokenRules_OfferMint"

	TestTokenV2RulesTemplateID = "#splice-test-token-v2:Splice.Testing.Tokens.TestTokenV2:TokenRules"

	TestTokenV2HoldingTemplateID = "#splice-test-token-v2:Splice.Testing.Tokens.TestTokenV2.Holding:Token"
)
