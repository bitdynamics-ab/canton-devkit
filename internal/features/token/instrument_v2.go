package token

import (
	"context"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"
	regstate "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

var findTokenRulesDisclosedFn = findTokenRulesDisclosed
var mintViaOfferMintFn = mintViaOfferMint

func ensureTokenRules(out io.Writer, opts CreateOptions) ([]string, error) {
	ctx := context.Background()
	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	admin := opts.Issuer

	if admin != "" {
		_ = client.GrantUserActAndReadAs(ctx, exerciseUserID, []string{admin})
	}

	vetted, err := ensureTokenDARs(ctx, opts, out)
	if err != nil {
		return nil, err
	}

	existing, err := findTokenRules(ctx, client, admin)
	if err != nil {
		return vetted, fmt.Errorf("look up existing TokenRules: %w", err)
	}
	if existing != "" {
		return vetted, nil
	}
	_, err = createTokenRules(ctx, client, admin)
	return vetted, err
}

func runMintLive(ctx context.Context, out io.Writer, opts MintOptions, ref regstate.TokenRef) error {
	if opts.To == ref.IssuerParty {
		return fmt.Errorf("cannot self-mint: the test token cannot mint to the issuer's own party (%s) — "+
			"mint to a distinct party", ref.IssuerParty)
	}

	conn := LedgerConn{
		Endpoint:  opts.Endpoint,
		Insecure:  opts.Insecure,
		Instance:  opts.Instance,
		Role:      opts.Role,
		Endpoints: opts.Endpoints,
	}
	acceptConn, err := connForParty(conn, opts.Instance, opts.To)
	if err != nil {
		return err
	}
	client, cleanup, err := dialSenderFn(ctx, conn)
	if err != nil {
		return err
	}
	defer cleanup()

	admin := ref.IssuerParty
	tokenRulesCID, tokenRulesDisc, err := findTokenRulesDisclosedFn(ctx, client, admin)
	if err != nil {
		return fmt.Errorf("look up TokenRules: %w", err)
	}
	if tokenRulesCID == "" {
		return fmt.Errorf("no on-ledger TokenRules for issuer %s — "+
			"run `localnet token create --endpoint ...` first", admin)
	}

	offerCID, err := mintViaOfferMintFn(ctx, client, admin, tokenRulesCID, opts.To, opts.Amount, ref.InstrumentID)
	if err != nil {
		return err
	}
	emit(out, "mint: offered", map[string]any{
		"offer_cid": offerCID, "to": opts.To, "amount": opts.Amount,
	})

	acceptClient := client
	if acceptConn.Role != conn.Role {
		var acceptCleanup func()
		acceptClient, acceptCleanup, err = dialLedgerConcreteFn(ctx, acceptConn)
		if err != nil {
			return fmt.Errorf("dial receiver participant for mint accept: %w", err)
		}
		defer acceptCleanup()
		if err := awaitContract(ctx, acceptClient, acceptConn.Role, offerCID); err != nil {
			return fmt.Errorf("accept mint offer: %w", err)
		}
	}
	if err := acceptMintOffer(ctx, acceptClient, opts.To, offerCID, tokenRulesCID, tokenRulesDisc); err != nil {
		return fmt.Errorf("accept mint offer: %w", err)
	}
	emit(out, "mint: accepted", map[string]any{
		"instrument": ref.Symbol, "to": opts.To, "amount": opts.Amount,
	})
	return nil
}

func runBurnLive(ctx context.Context, out io.Writer, opts BurnOptions, ref regstate.TokenRef) error {
	conn := LedgerConn{
		Endpoint: opts.Endpoint, Token: opts.Token,
		Insecure: opts.Insecure, Instance: opts.Instance, Role: opts.Role,
		Endpoints: opts.Endpoints,
	}
	issuerConn, err := connForParty(conn, opts.Instance, ref.IssuerParty)
	if err != nil {
		return err
	}
	if issuerConn.Endpoint != conn.Endpoint {
		return burnThroughIssuer(ctx, out, opts, ref, issuerConn)
	}
	archived, change, err := archiveHoldings(ctx, conn, opts.From, opts.Amount, ref)
	if err != nil {
		return err
	}
	emit(out, "burn complete", map[string]any{
		"instrument": ref.Symbol, "from": opts.From, "amount": opts.Amount,
		"holdings_archived": archived, "change": change,
	})
	return nil
}

func burnThroughIssuer(ctx context.Context, out io.Writer, opts BurnOptions, ref regstate.TokenRef, issuerConn LedgerConn) error {
	emit(out, "burn: moving the amount to the issuer first", map[string]any{
		"issuer": ref.IssuerParty, "validator": issuerConn.Role,
	})
	offer, err := runTransferOnLedgerFn(ctx, out, TransferOptions{
		Instance: opts.Instance, Instrument: opts.Instrument,
		From: opts.From, To: ref.IssuerParty, Amount: opts.Amount, AutoAccept: true,
		Endpoint: opts.Endpoint, Token: opts.Token, Role: opts.Role, Insecure: opts.Insecure,
		Endpoints: opts.Endpoints,
	}, ref)
	if err != nil && offer != "" {
		return fmt.Errorf("nothing was burned, and %s stays locked in the pending offer %s to the issuer: %w", opts.Amount, offer, err)
	}
	if err != nil {
		return fmt.Errorf("nothing was burned: move %s to the issuer: %w", opts.Amount, err)
	}
	if _, _, err := archiveHoldings(ctx, issuerConn, ref.IssuerParty, opts.Amount, ref); err != nil {
		return fmt.Errorf("the issuer now holds the %s from %s, but it is not burned; to finish, run "+
			"`"+invocation.Name()+" localnet token burn --instance %s --instrument %s --from %s --amount %s`: %w",
			opts.Amount, opts.From, opts.Instance, opts.Instrument, ref.IssuerParty, opts.Amount, err)
	}
	emit(out, "burn complete", map[string]any{
		"instrument": ref.Symbol, "from": opts.From, "amount": opts.Amount,
	})
	return nil
}

func archiveHoldings(ctx context.Context, conn LedgerConn, owner, amount string, ref regstate.TokenRef) (int, string, error) {
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return 0, "", err
	}
	defer cleanup()

	holdings, err := listSenderHoldings(ctx, client, owner, ref.InstrumentID)
	if err != nil {
		return 0, "", fmt.Errorf("list holdings for %s: %w", owner, err)
	}
	picked, change, err := computeBurn(holdings, amount)
	if err != nil {
		return 0, "", err
	}
	admin := inferAdminFromHoldings(picked)
	if admin == "" {
		admin = ref.IssuerParty
	}

	pkgID, err := resolvePackageID(ctx, client, "splice-test-token-v2")
	if err != nil {
		return 0, "", err
	}
	_, hMod, hEntity := splitInterfaceID(TestTokenV2HoldingTemplateID)
	holdingTID := &lapiv2.Identifier{PackageId: pkgID, ModuleName: hMod, EntityName: hEntity}

	commands := make([]*lapiv2.Command, 0, len(picked)+1)
	for _, h := range picked {
		commands = append(commands, &lapiv2.Command{
			Command: &lapiv2.Command_Exercise{
				Exercise: &lapiv2.ExerciseCommand{
					TemplateId:     holdingTID,
					ContractId:     h.ContractID,
					Choice:         "Archive",
					ChoiceArgument: recordValue(nil),
				},
			},
		})
	}
	if change != "" && change != "0" {
		commands = append(commands, &lapiv2.Command{
			Command: &lapiv2.Command_Create{
				Create: &lapiv2.CreateCommand{
					TemplateId:      holdingTID,
					CreateArguments: buildHoldingRecord(picked[0], change),
				},
			},
		})
	}

	actAs := burnActAs(picked, admin)
	if _, err := submitForTransactionMulti(ctx, client, actAs, commands, nil,
		createdContractFormat(owner, "")); err != nil {
		return 0, "", fmt.Errorf("archive holdings (burn): %w", err)
	}

	return len(picked), change, nil
}

func computeBurn(holdings []holdingRef, amount string) ([]holdingRef, string, error) {
	picked, sum, err := selectInputHoldings(holdings, amount)
	if err != nil {
		return nil, "", err
	}
	s, _ := new(big.Float).SetString(sum)
	a, _ := new(big.Float).SetString(amount)
	change := new(big.Float).Sub(s, a)
	if change.Sign() <= 0 {
		return picked, "0", nil
	}
	return picked, strings.TrimRight(strings.TrimRight(change.Text('f', 10), "0"), "."), nil
}

func burnActAs(picked []holdingRef, admin string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	for _, h := range picked {
		add(h.Owner)
		add(h.Provider)
	}
	add(admin)
	return out
}

func buildHoldingRecord(from holdingRef, amount string) *lapiv2.Record {
	owner := from.Owner
	acct := registry.Account{Owner: &owner, ID: from.AccountID}
	if from.Provider != "" {
		p := from.Provider
		acct.Provider = &p
	}
	view := recordValue([]field{
		{"account", buildAccountRecord(acct)},
		{"instrumentId", buildInstrumentIDRecord(registry.InstrumentID{Admin: from.Admin, ID: from.Instrument})},
		{"amount", numericValue(amount)},
		{"lock", &lapiv2.Value{Sum: &lapiv2.Value_Optional{Optional: &lapiv2.Optional{}}}},
		{"meta", buildMetadataRecord(registry.Metadata{Values: map[string]string{}})},
	})
	return &lapiv2.Record{Fields: []*lapiv2.RecordField{{Label: "holding", Value: view}}}
}

func acceptMintOffer(ctx context.Context, client *ledger.Client, receiver, offerCID, tokenRulesCID string, tokenRulesDisc *lapiv2.DisclosedContract) error {
	choiceArg := recordValue([]field{
		{"actors", listValue([]string{receiver}, partyValue)},
		{"extraArgs", buildTestTokenExtraArgs(tokenRulesCID, nil)},
	})
	pkg, mod, entity := splitInterfaceID(TransferInstructionInterfaceV2)
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId:     &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				ContractId:     offerCID,
				Choice:         "TransferInstruction_Accept",
				ChoiceArgument: choiceArg,
			},
		},
	}
	var disclosed []*lapiv2.DisclosedContract
	if tokenRulesDisc != nil {
		disclosed = []*lapiv2.DisclosedContract{tokenRulesDisc}
	}
	_, err := submitForTransaction(ctx, client, receiver, []*lapiv2.Command{exercise}, disclosed,
		createdContractFormat(receiver, ""))
	return err
}

const (
	accountConfigsContextKey = "testTokenV2/accountConfigs"
	tokenRulesContextKey     = "testTokenV2/tokenRules"
)

func createTokenRules(ctx context.Context, client *ledger.Client, admin string) (string, error) {
	pkgID, err := resolvePackageID(ctx, client, "splice-test-token-v2")
	if err != nil {
		return "", err
	}
	_, mod, entity := splitInterfaceID(TestTokenV2RulesTemplateID)
	create := &lapiv2.Command{
		Command: &lapiv2.Command_Create{
			Create: &lapiv2.CreateCommand{
				TemplateId: &lapiv2.Identifier{
					PackageId:  pkgID,
					ModuleName: mod,
					EntityName: entity,
				},
				CreateArguments: &lapiv2.Record{
					Fields: []*lapiv2.RecordField{
						{Label: "admin", Value: partyValue(admin)},
					},
				},
			},
		},
	}
	resp, err := submitForTransaction(ctx, client, admin, []*lapiv2.Command{create}, nil,
		createdContractFormat(admin, ""))
	if err != nil {
		return "", fmt.Errorf("create TokenRules: %w", err)
	}
	cid := firstCreatedOfTemplate(resp, "TokenRules")
	if cid == "" {
		return "", fmt.Errorf("TokenRules created but contract id not found in transaction response")
	}
	return cid, nil
}

func findTokenRules(ctx context.Context, client *ledger.Client, admin string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return "", fmt.Errorf("ledger end: %w", err)
	}
	pkg, mod, entity := splitInterfaceID(TestTokenV2RulesTemplateID)
	req := ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{
				admin: {Cumulative: []*lapiv2.CumulativeFilter{{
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
		return "", fmt.Errorf("query TokenRules: %w", err)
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

func findTokenRulesDisclosed(ctx context.Context, client *ledger.Client, admin string) (string, *lapiv2.DisclosedContract, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("ledger end: %w", err)
	}
	pkg, mod, entity := splitInterfaceID(TestTokenV2RulesTemplateID)
	req := ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{
				admin: {Cumulative: []*lapiv2.CumulativeFilter{{
					IdentifierFilter: &lapiv2.CumulativeFilter_TemplateFilter{
						TemplateFilter: &lapiv2.TemplateFilter{
							TemplateId:              &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
							IncludeCreatedEventBlob: true,
						},
					},
				}}},
			},
		},
	}
	stream, err := client.ActiveContracts(ctx, req)
	if err != nil {
		return "", nil, fmt.Errorf("query TokenRules: %w", err)
	}
	for item := range stream {
		if item.Err != nil {
			return "", nil, item.Err
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		ac := entry.ActiveContract
		ce := ac.GetCreatedEvent()
		if ce == nil {
			continue
		}
		disc := &lapiv2.DisclosedContract{
			TemplateId:       ce.GetTemplateId(),
			ContractId:       ce.GetContractId(),
			CreatedEventBlob: ce.GetCreatedEventBlob(),
			SynchronizerId:   ac.GetSynchronizerId(),
		}
		return ce.GetContractId(), disc, nil
	}
	return "", nil, nil
}

func mintViaOfferMint(
	ctx context.Context,
	client *ledger.Client,
	admin, tokenRulesCID, receiver, amount, instrumentID string,
) (string, error) {
	offeredAt := time.Now().UTC().Add(-5 * time.Second)
	ownerParty := receiver
	receiverAccount := registry.Account{Owner: &ownerParty, ID: ""}
	choiceArg := recordValue([]field{
		{"receiver", buildAccountRecord(receiverAccount)},
		{"amount", numericValue(amount)},
		{"instrumentId", buildInstrumentIDRecord(registry.InstrumentID{Admin: admin, ID: instrumentID})},
		{"offeredAt", timestampValue(offeredAt)},
		{"receiverConfig", buildAccountConfigRecord(admin, receiver)},
	})
	pkg, mod, entity := splitInterfaceID(TestTokenV2RulesTemplateID)
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId:     &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				ContractId:     tokenRulesCID,
				Choice:         TestTokenV2OfferMintChoice,
				ChoiceArgument: choiceArg,
			},
		},
	}
	resp, err := submitForTransaction(ctx, client, admin, []*lapiv2.Command{exercise}, nil,
		createdContractFormat(admin, ""))
	if err != nil {
		return "", fmt.Errorf("exercise TokenRules_OfferMint: %w", err)
	}
	cid := firstCreatedOfTemplate(resp, "TokenTransferOffer")
	if cid == "" {
		return "", fmt.Errorf("OfferMint succeeded but offer contract id not found")
	}
	return cid, nil
}

func buildAccountConfigRecord(admin, owner string) *lapiv2.Value {
	ownerParty := owner
	account := registry.Account{Owner: &ownerParty, ID: ""}
	return recordValue([]field{
		{"admin", partyValue(admin)},
		{"account", buildAccountRecord(account)},
		{"ownerConfig", buildPartyConfigRecord(true, false)},
		{"providerConfig", buildPartyConfigRecord(false, false)},
	})
}

func buildPartyConfigRecord(canInitiate, mustApprove bool) *lapiv2.Value {
	return recordValue([]field{
		{"canInitiate", boolValue(canInitiate)},
		{"mustApprove", boolValue(mustApprove)},
	})
}

func boolValue(b bool) *lapiv2.Value {
	return &lapiv2.Value{Sum: &lapiv2.Value_Bool{Bool: b}}
}

func resolvePackageID(ctx context.Context, client *ledger.Client, name string) (string, error) {
	resp, err := client.ListKnownPackages(ctx)
	if err != nil {
		return "", fmt.Errorf("list known packages: %w", err)
	}
	for _, p := range resp.GetPackageDetails() {
		if p.GetName() == name {
			return p.GetPackageId(), nil
		}
	}
	return "", fmt.Errorf("package %q not known to this participant — "+
		"upload it first (`localnet dar upload <%s.dar>`)", name, name)
}

func submitForTransaction(
	ctx context.Context,
	client *ledger.Client,
	actAs string,
	commands []*lapiv2.Command,
	disclosed []*lapiv2.DisclosedContract,
	txFormat *lapiv2.TransactionFormat,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	return submitForTransactionMulti(ctx, client, []string{actAs}, commands, disclosed, txFormat)
}

func submitForTransactionMulti(
	ctx context.Context,
	client *ledger.Client,
	actAs []string,
	commands []*lapiv2.Command,
	disclosed []*lapiv2.DisclosedContract,
	txFormat *lapiv2.TransactionFormat,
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
		TransactionFormat: txFormat,
	}
	subCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return client.SubmitAndWaitForTransaction(subCtx, req)
}

const accountConfigTemplateID = "#splice-test-token-v2:Splice.Testing.Tokens.TestTokenV2.AccountConfig:AccountConfig"

func createAccountConfig(ctx context.Context, client *ledger.Client, admin, owner, provider string) (string, error) {
	pkgID, err := resolvePackageID(ctx, client, "splice-test-token-v2")
	if err != nil {
		return "", err
	}
	_, mod, entity := splitInterfaceID(accountConfigTemplateID)
	ownerParty := owner
	providerParty := provider
	account := registry.Account{Owner: &ownerParty, Provider: &providerParty, ID: ""}
	create := &lapiv2.Command{
		Command: &lapiv2.Command_Create{
			Create: &lapiv2.CreateCommand{
				TemplateId: &lapiv2.Identifier{PackageId: pkgID, ModuleName: mod, EntityName: entity},
				CreateArguments: &lapiv2.Record{Fields: []*lapiv2.RecordField{
					{Label: "admin", Value: partyValue(admin)},
					{Label: "account", Value: buildAccountRecord(account)},
					{Label: "ownerConfig", Value: buildPartyConfigRecord(true, true)},
					{Label: "providerConfig", Value: buildPartyConfigRecord(false, false)},
				}},
			},
		},
	}
	resp, err := submitForTransactionMulti(ctx, client, []string{owner, provider},
		[]*lapiv2.Command{create}, nil, createdContractFormat(owner, ""))
	if err != nil {
		return "", fmt.Errorf("create AccountConfig: %w", err)
	}
	cid := firstCreatedOfTemplate(resp, "AccountConfig")
	if cid == "" {
		return "", fmt.Errorf("AccountConfig created but contract id not found")
	}
	return cid, nil
}

func createdContractFormat(party, interfaceID string) *lapiv2.TransactionFormat {
	var cumulative []*lapiv2.CumulativeFilter
	if interfaceID != "" {
		pkg, mod, entity := splitInterfaceID(interfaceID)
		cumulative = []*lapiv2.CumulativeFilter{{
			IdentifierFilter: &lapiv2.CumulativeFilter_InterfaceFilter{
				InterfaceFilter: &lapiv2.InterfaceFilter{
					InterfaceId:          &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
					IncludeInterfaceView: true,
				},
			},
		}}
	} else {
		cumulative = []*lapiv2.CumulativeFilter{{
			IdentifierFilter: &lapiv2.CumulativeFilter_WildcardFilter{
				WildcardFilter: &lapiv2.WildcardFilter{},
			},
		}}
	}
	return &lapiv2.TransactionFormat{
		TransactionShape: lapiv2.TransactionShape_TRANSACTION_SHAPE_ACS_DELTA,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: map[string]*lapiv2.Filters{party: {Cumulative: cumulative}},
			Verbose:        true,
		},
	}
}

func firstCreatedOfTemplate(resp *lapiv2.SubmitAndWaitForTransactionResponse, entity string) string {
	tx := resp.GetTransaction()
	if tx == nil {
		return ""
	}
	for _, ev := range tx.GetEvents() {
		created := ev.GetCreated()
		if created == nil {
			continue
		}
		if created.GetTemplateId().GetEntityName() == entity {
			return created.GetContractId()
		}
	}
	return ""
}
