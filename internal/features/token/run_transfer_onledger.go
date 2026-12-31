package token

import (
	"context"
	"fmt"
	"io"
	"sort"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	regstate "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

var runTransferOnLedgerFn = runTransferLiveOnLedger

var runAcceptOnLedgerFn = runAcceptOnLedgerIfTestToken

var runTransferOffLedgerFn = runTransferOffLedger

var runAcceptOffLedgerFn = runAcceptLive

type tokenAccount struct {
	Owner      string
	Provider   string
	AccountID  string
	Admin      string
	Instrument string
}

func (a tokenAccount) registryAccount() registry.Account {
	owner := a.Owner
	acct := registry.Account{Owner: &owner, ID: a.AccountID}
	if a.Provider != "" {
		p := a.Provider
		acct.Provider = &p
	}
	return acct
}

func runTransferLiveOnLedger(ctx context.Context, out io.Writer, opts TransferOptions, ref regstate.TokenRef) (string, error) {
	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,

		Endpoints: opts.Endpoints,
	}
	client, cleanup, err := dialSenderFn(ctx, conn)
	if err != nil {
		return "", err
	}
	defer cleanup()
	ledgers := newValidatorClients(conn, client)
	defer ledgers.close()

	admin := ref.IssuerParty
	tokenRules, issuerConn, err := ledgers.tokenRules(ctx, conn, admin)
	if err != nil {
		return "", err
	}
	tokenRulesCID := tokenRules.GetContractId()
	issuerApart := issuerConn.Endpoint != conn.Endpoint

	holdings, err := listSenderHoldings(ctx, client, opts.From, ref.InstrumentID)
	if err != nil {
		return "", fmt.Errorf("list sender holdings: %w", err)
	}
	senderAcct, picked, total, err := selectSenderAccountAndInputs(holdings, opts.Amount)
	if err != nil {
		return "", err
	}
	if senderAcct.Admin != "" {
		admin = senderAcct.Admin
	}
	instrumentID := senderAcct.Instrument
	if instrumentID == "" {
		instrumentID = ref.InstrumentID
	}
	emit(out, "transfer: selected", map[string]any{
		"input_count": len(picked), "total_input": total, "amount": opts.Amount,
		"sender_account": senderAcct.Owner, "provider": senderAcct.Provider,
	})

	var accountConfigCIDs []string
	if senderAcct.Provider != "" {
		cid, err := findOrCreateAccountConfig(ctx, client, admin, senderAcct.Owner, senderAcct.Provider)
		if err != nil {
			return "", fmt.Errorf("ensure sender account config: %w", err)
		}
		accountConfigCIDs = []string{cid}
	}

	requestedAt, executeBefore := transferTimes()
	transferArgs := registry.TransferArgs{
		Sender:           senderAcct.registryAccount(),
		Receiver:         registry.NewOwnedAccount(opts.To),
		Amount:           opts.Amount,
		InstrumentID:     registry.InstrumentID{Admin: admin, ID: instrumentID},
		RequestedAt:      requestedAt,
		ExecuteBefore:    executeBefore,
		InputHoldingCids: contractIDsOf(picked),
		Meta:             registry.Metadata{Values: map[string]string{}},
	}

	senderParties := accountPartiesOf(admin, senderAcct.Owner, senderAcct.Provider)
	factoryActAs := dedupParties(append(append([]string{}, senderParties...), admin))
	var factoryDisclosed []*lapiv2.DisclosedContract
	if issuerApart {
		factoryActAs = senderParties
		factoryDisclosed = []*lapiv2.DisclosedContract{tokenRules}
	}

	if opts.Atomic && opts.AutoAccept && !opts.NoWait {
		return runTransferOnLedgerBatched(
			ctx, out, client, opts, admin, tokenRulesCID,
			senderAcct, senderParties, transferArgs, accountConfigCIDs,
		)
	}

	autoAccept := opts.AutoAccept && !opts.NoWait
	receiverConn := conn
	if autoAccept {
		if receiverConn, err = connForParty(conn, opts.Instance, opts.To); err != nil {
			return "", err
		}
	}
	resp, err := exerciseTestTokenTransferFactory(
		ctx, client, tokenRulesCID, factoryActAs, senderParties, transferArgs, accountConfigCIDs, factoryDisclosed,
	)
	if err != nil {
		return "", fmt.Errorf("exercise on-ledger TransferFactory_Transfer: %w", err)
	}
	instructionID := findCreatedInstructionID(resp, genV2)
	emit(out, "transfer: submitted", map[string]any{
		"transfer_instruction_id": instructionID,
		"update_id":               resp.GetTransaction().GetUpdateId(),
		"factory_admin":           admin,
	})

	if autoAccept && instructionID != "" {
		acceptClient, err := ledgers.client(ctx, receiverConn)
		if err != nil {
			return instructionID, fmt.Errorf("dial receiver participant for accept: %w", err)
		}
		receiverParties := accountPartiesOf(admin, opts.To, "")
		acceptActAs := dedupParties(append(append(append([]string{}, senderParties...), receiverParties...), admin))
		var acceptDisclosed []*lapiv2.DisclosedContract
		if issuerApart || receiverConn.Endpoint != conn.Endpoint {
			acceptDisclosed, err = transferAcceptDisclosures(ctx, tokenRules, client, senderAcct.Owner, instructionID, accountConfigCIDs)
			if err != nil {
				return instructionID, fmt.Errorf("auto-accept on-ledger transfer %s: %w", instructionID, err)
			}
			acceptActAs = receiverParties
		}
		if receiverConn.Endpoint != conn.Endpoint {
			if err := awaitContract(ctx, acceptClient, receiverConn.Role, instructionID); err != nil {
				return instructionID, fmt.Errorf("auto-accept on-ledger transfer %s: %w", instructionID, err)
			}
		}
		if err := acceptTestTokenTransfer(
			ctx, acceptClient, instructionID, acceptActAs, receiverParties, tokenRulesCID, accountConfigCIDs, acceptDisclosed,
		); err != nil {
			return instructionID, fmt.Errorf("auto-accept on-ledger transfer %s: %w", instructionID, err)
		}
		emit(out, "transfer accepted", map[string]any{
			"transfer_instruction_id": instructionID,
			"receiver":                opts.To,
		})
	}
	return instructionID, nil
}

func runAcceptOnLedgerIfTestToken(ctx context.Context, out io.Writer, opts AcceptOptions) (bool, error) {
	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,

		Endpoints: opts.Endpoints,
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return false, nil
	}
	defer cleanup()
	ledgers := newValidatorClients(conn, client)
	defer ledgers.close()

	if err := awaitContract(ctx, client, conn.Role, opts.TransferInstructionID); err != nil {
		return true, err
	}
	parties, _ := client.ResolveActAndReadParties(ctx)
	if opts.Party != "" {
		parties = append([]string{opts.Party}, parties...)
	}
	sender, receiver, admin, ok := fetchOfferTransfer(ctx, client, dedupParties(parties), opts.TransferInstructionID)
	if !ok || admin == "" {
		return false, nil
	}
	tokenRules, issuerConn, err := ledgers.tokenRules(ctx, conn, admin)
	if err != nil {
		issuerElsewhere := issuerConn.Endpoint != conn.Endpoint
		if !issuerElsewhere {
			err = nil
		}
		return issuerElsewhere, err
	}
	tokenRulesCID := tokenRules.GetContractId()

	var configCIDs []string
	for _, a := range []tokenAccount{sender, receiver} {
		if a.Provider == "" {
			continue
		}
		cid, cerr := findOrCreateAccountConfig(ctx, client, admin, a.Owner, a.Provider)
		if cerr != nil {
			return true, fmt.Errorf("ensure account config: %w", cerr)
		}
		configCIDs = append(configCIDs, cid)
	}

	receiverConn, err := connForParty(conn, opts.Instance, receiver.Owner)
	if err != nil {
		return true, err
	}
	acceptClient, err := ledgers.client(ctx, receiverConn)
	if err != nil {
		return true, fmt.Errorf("dial receiver participant for accept: %w", err)
	}
	if receiverConn.Endpoint != conn.Endpoint {
		if err := awaitContract(ctx, acceptClient, receiverConn.Role, opts.TransferInstructionID); err != nil {
			return true, err
		}
	}
	actors := accountPartiesOf(admin, receiver.Owner, receiver.Provider)
	actAs := dedupParties(append(append(
		append([]string{}, accountPartiesOf(admin, sender.Owner, sender.Provider)...),
		actors...), admin))
	var disclosed []*lapiv2.DisclosedContract
	senderConn, err := connForParty(conn, opts.Instance, sender.Owner)
	if err != nil {
		return true, err
	}
	if issuerConn.Endpoint != receiverConn.Endpoint || senderConn.Endpoint != receiverConn.Endpoint {
		senderClient, err := ledgers.client(ctx, senderConn)
		if err != nil {
			return true, fmt.Errorf("dial the sender's validator %s: %w", senderConn.Role, err)
		}
		disclosed, err = transferAcceptDisclosures(ctx, tokenRules, senderClient, sender.Owner, opts.TransferInstructionID, configCIDs)
		if err != nil {
			return true, err
		}
		actAs = actors
	}
	if err := acceptTestTokenTransfer(ctx, acceptClient, opts.TransferInstructionID, actAs, actors, tokenRulesCID, configCIDs, disclosed); err != nil {
		return true, fmt.Errorf("exercise on-ledger TransferInstruction_Accept: %w", err)
	}
	emit(out, "accept: submitted", map[string]any{
		"transfer_instruction_id": opts.TransferInstructionID,
		"on_ledger":               true,
	})
	return true, nil
}

func fetchOfferTransfer(ctx context.Context, client *ledger.Client, parties []string, cid string) (sender, receiver tokenAccount, admin string, ok bool) {
	if len(parties) == 0 || cid == "" {
		return tokenAccount{}, tokenAccount{}, "", false
	}
	byParty := make(map[string]*lapiv2.Filters, len(parties))
	for _, p := range parties {
		byParty[p] = &lapiv2.Filters{}
	}
	resp, err := client.EventsByContractId(ctx, &lapiv2.GetEventsByContractIdRequest{
		ContractId:  cid,
		EventFormat: &lapiv2.EventFormat{FiltersByParty: byParty, Verbose: true},
	})
	if err != nil {
		return tokenAccount{}, tokenAccount{}, "", false
	}
	cev := resp.GetCreated()
	if cev == nil || cev.GetCreatedEvent() == nil {
		return tokenAccount{}, tokenAccount{}, "", false
	}
	return extractTransferFromArgs(cev.GetCreatedEvent().GetCreateArguments())
}

func extractTransferFromArgs(args *lapiv2.Record) (sender, receiver tokenAccount, admin string, ok bool) {
	if args == nil {
		return tokenAccount{}, tokenAccount{}, "", false
	}
	var transferRec *lapiv2.Record
	for _, f := range args.Fields {
		if f.Label == "transfer" {
			transferRec = recordOf(f.Value)
			break
		}
	}
	if transferRec == nil {
		return tokenAccount{}, tokenAccount{}, "", false
	}
	var instrumentID string
	for _, f := range transferRec.Fields {
		switch f.Label {
		case "sender":
			sender = accountFromRecord(recordOf(f.Value))
		case "receiver":
			receiver = accountFromRecord(recordOf(f.Value))
		case "instrumentId":
			if rec := recordOf(f.Value); rec != nil {
				for _, af := range rec.Fields {
					switch af.Label {
					case "admin":
						admin = partyOf(af.Value)
					case "id":
						instrumentID = textOf(af.Value)
					}
				}
			}
		}
	}
	sender.Admin, sender.Instrument = admin, instrumentID
	receiver.Admin, receiver.Instrument = admin, instrumentID
	if admin == "" {
		return tokenAccount{}, tokenAccount{}, "", false
	}
	return sender, receiver, admin, true
}

func accountFromRecord(rec *lapiv2.Record) tokenAccount {
	if rec == nil {
		return tokenAccount{}
	}
	var a tokenAccount
	for _, af := range rec.Fields {
		switch af.Label {
		case "owner":
			a.Owner = optionalPartyOf(af.Value)
		case "provider":
			a.Provider = optionalPartyOf(af.Value)
		case "id":
			a.AccountID = textOf(af.Value)
		}
	}
	return a
}

func exerciseTestTokenTransferFactory(
	ctx context.Context,
	client *ledger.Client,
	tokenRulesCID string,
	actAs []string,
	actors []string,
	transferArgs registry.TransferArgs,
	accountConfigCIDs []string,
	disclosed []*lapiv2.DisclosedContract,
) (*lapiv2.SubmitAndWaitForTransactionResponse, error) {
	choiceArg := testTokenTransferFactoryArg(transferArgs, actors, tokenRulesCID, accountConfigCIDs)
	pkg, mod, entity := splitInterfaceID(TransferFactoryInterfaceV2)
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId:     &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				ContractId:     tokenRulesCID,
				Choice:         "TransferFactory_Transfer",
				ChoiceArgument: choiceArg,
			},
		},
	}
	return submitForTransactionMulti(ctx, client, actAs, []*lapiv2.Command{exercise}, disclosed,
		transferInstructionTxFormat(actAs[0], genV2))
}

func acceptTestTokenTransfer(
	ctx context.Context,
	client *ledger.Client,
	instructionID string,
	actAs []string,
	actors []string,
	tokenRulesCID string,
	accountConfigCIDs []string,
	disclosed []*lapiv2.DisclosedContract,
) error {
	choiceArg := testTokenAcceptArg(actors, tokenRulesCID, accountConfigCIDs)
	pkg, mod, entity := splitInterfaceID(TransferInstructionInterfaceV2)
	exercise := &lapiv2.Command{
		Command: &lapiv2.Command_Exercise{
			Exercise: &lapiv2.ExerciseCommand{
				TemplateId:     &lapiv2.Identifier{PackageId: pkg, ModuleName: mod, EntityName: entity},
				ContractId:     instructionID,
				Choice:         "TransferInstruction_Accept",
				ChoiceArgument: choiceArg,
			},
		},
	}
	_, err := submitForTransactionMulti(ctx, client, actAs, []*lapiv2.Command{exercise}, disclosed,
		createdContractFormat(actAs[0], ""))
	return err
}

func testTokenTransferFactoryArg(transferArgs registry.TransferArgs, actors []string, tokenRulesCID string, accountConfigCIDs []string) *lapiv2.Value {
	return recordValue([]field{
		{"transfer", buildTransferRecord(transferArgs, genV2)},
		{"actors", listValue(actors, partyValue)},
		{"extraArgs", buildTestTokenExtraArgs(tokenRulesCID, accountConfigCIDs)},
	})
}

func testTokenAcceptArg(actors []string, tokenRulesCID string, accountConfigCIDs []string) *lapiv2.Value {
	return recordValue([]field{
		{"actors", listValue(actors, partyValue)},
		{"extraArgs", buildTestTokenExtraArgs(tokenRulesCID, accountConfigCIDs)},
	})
}

func runTransferOnLedgerBatched(
	ctx context.Context,
	out io.Writer,
	client *ledger.Client,
	opts TransferOptions,
	admin, tokenRulesCID string,
	senderAcct tokenAccount,
	senderParties []string,
	transferArgs registry.TransferArgs,
	accountConfigCIDs []string,
) (string, error) {
	batchUser := senderParties[0]
	receiverParties := accountPartiesOf(admin, opts.To, "")
	actAs := dedupParties(append(append(append([]string{}, senderParties...), receiverParties...), admin))

	transferArg := testTokenTransferFactoryArg(transferArgs, senderParties, tokenRulesCID, accountConfigCIDs)
	acceptArg := testTokenAcceptArg(receiverParties, tokenRulesCID, accountConfigCIDs)
	actions := []batchAction{
		tsaTransferFactoryTransferV2(tokenRulesCID, transferArg),
		tsaTransferInstructionAcceptV2(tokenRulesCID, acceptArg),
	}

	inputHoldings := []scopedHoldings{{
		Admin:       admin,
		Account:     senderAcct.registryAccount(),
		Instrument:  transferArgs.InstrumentID.ID,
		HoldingCIDs: transferArgs.InputHoldingCids,
	}}

	res, err := executeBatch(ctx, client, batchUser, actAs, inputHoldings, actions, false)
	if err != nil {
		return "", fmt.Errorf(
			"atomic transfer+accept batching is experimental and not yet supported on this "+
				"Splice version (the accept leg can't reference the transfer leg's instruction "+
				"within one BatchingUtility_ExecuteBatch); nothing was committed — re-run "+
				"without --atomic for the sequential path. underlying: %w", err)
	}
	emit(out, "transfer batched", map[string]any{
		"update_id":    res.UpdateID,
		"action_count": len(res.Actions),
		"receiver":     opts.To,
		"atomic":       true,
	})
	return "", nil
}

func selectSenderAccountAndInputs(holdings []holdingRef, amount string) (tokenAccount, []holdingRef, string, error) {
	if len(holdings) == 0 {
		return tokenAccount{}, nil, "", fmt.Errorf("sender holds no units of this instrument")
	}
	groups := map[string][]holdingRef{}
	var order []string
	for _, h := range holdings {
		k := h.Provider + "\x00" + h.AccountID + "\x00" + h.Admin + "\x00" + h.Instrument
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], h)
	}
	sort.Strings(order)
	var lastErr error
	for _, k := range order {
		g := groups[k]
		picked, total, err := selectInputHoldings(g, amount)
		if err != nil {
			lastErr = err
			continue
		}
		h0 := g[0]
		return tokenAccount{
			Owner:      h0.Owner,
			Provider:   h0.Provider,
			AccountID:  h0.AccountID,
			Admin:      h0.Admin,
			Instrument: h0.Instrument,
		}, picked, total, nil
	}
	if lastErr != nil {
		return tokenAccount{}, nil, "", lastErr
	}
	return tokenAccount{}, nil, "", fmt.Errorf("no single account covers %s", amount)
}

func findOrCreateAccountConfig(ctx context.Context, client *ledger.Client, admin, owner, provider string) (string, error) {
	cid, err := findAccountConfigCID(ctx, client, admin, owner, provider)
	if err != nil {
		return "", err
	}
	if cid != "" {
		return cid, nil
	}
	return createAccountConfig(ctx, client, admin, owner, provider)
}

func findAccountConfigCID(ctx context.Context, client *ledger.Client, admin, owner, provider string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return "", fmt.Errorf("ledger end: %w", err)
	}
	pkg, mod, entity := splitInterfaceID(accountConfigTemplateID)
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
			Verbose: true,
		},
	}
	stream, err := client.ActiveContracts(ctx, req)
	if err != nil {
		return "", fmt.Errorf("query AccountConfig: %w", err)
	}
	for item := range stream {
		if item.Err != nil {
			return "", item.Err
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		created := entry.ActiveContract.GetCreatedEvent()
		if created == nil {
			continue
		}
		if accountConfigMatches(created.GetCreateArguments(), owner, provider) {
			return created.GetContractId(), nil
		}
	}
	return "", nil
}

func accountConfigMatches(args *lapiv2.Record, owner, provider string) bool {
	if args == nil {
		return false
	}
	for _, f := range args.Fields {
		if f.Label != "account" {
			continue
		}
		rec := recordOf(f.Value)
		if rec == nil {
			return false
		}
		var gotOwner, gotProvider string
		for _, af := range rec.Fields {
			switch af.Label {
			case "owner":
				gotOwner = optionalPartyOf(af.Value)
			case "provider":
				gotProvider = optionalPartyOf(af.Value)
			}
		}
		return gotOwner == owner && gotProvider == provider
	}
	return false
}

func accountPartiesOf(admin, owner, provider string) []string {
	principal := owner
	if principal == "" {
		principal = admin
	}
	if provider != "" && provider != principal {
		return []string{principal, provider}
	}
	return []string{principal}
}

func dedupParties(in []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, p := range in {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}
