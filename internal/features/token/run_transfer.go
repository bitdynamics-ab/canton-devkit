package token

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sort"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

func runTransferLive(ctx context.Context, out io.Writer, opts TransferOptions) (string, Generation, error) {
	regBaseURL, regHost, err := resolveRegistryURL(opts.Instance, opts.RegistryURL)
	if err != nil {
		return "", 0, err
	}
	ref := instrumentRefOrRaw(opts.Instance, opts.Instrument)

	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return "", 0, err
	}
	defer cleanup()

	holdings, err := listSenderHoldings(ctx, client, opts.From, ref.InstrumentID)
	if err != nil {
		return "", 0, fmt.Errorf("list sender holdings: %w", err)
	}
	picked, total, err := selectInputHoldings(holdings, opts.Amount)
	if err != nil {
		return "", 0, err
	}
	emit(out, "transfer: selected", map[string]any{
		"input_count": len(picked), "total_input": total, "amount": opts.Amount,
	})

	gen := pickGeneration(picked)

	regCli, err := registry.Dial(registry.DialOptions{
		BaseURL:    regBaseURL,
		HostHeader: regHost,
		Token:      registry.StaticToken(resolveRegistryToken(opts.Token, opts.Instance, opts.Role)),
		Version:    registryVersionSeg(gen),
	})
	if err != nil {
		return "", 0, fmt.Errorf("dial registry: %w", err)
	}
	admin := ref.IssuerParty
	if admin == "" {
		admin = inferAdminFromHoldings(holdings)
	}
	if admin == "" {
		return "", 0, fmt.Errorf("could not determine instrument admin party — pass an instrument with a recorded issuer or rely on at least one holding being present for the sender")
	}
	requestedAt, executeBefore := transferTimes()
	transferArgs := registry.TransferArgs{
		Sender:           registry.NewOwnedAccount(opts.From),
		Receiver:         registry.NewOwnedAccount(opts.To),
		Amount:           opts.Amount,
		InstrumentID:     registry.InstrumentID{Admin: admin, ID: ref.InstrumentID},
		RequestedAt:      requestedAt,
		ExecuteBefore:    executeBefore,
		InputHoldingCids: contractIDsOf(picked),
		Meta:             registry.Metadata{Values: map[string]string{}},
	}
	factoryReq := registry.TransferFactoryRequest{
		ChoiceArguments: registry.TransferFactoryChoiceArgs{
			Version:       registryVersionSeg(gen),
			ExpectedAdmin: admin,
			Transfer:      transferArgs,
			Actors:        []string{opts.From},
			ExtraArgs: registry.ExtraArgs{
				Context: registry.Metadata{Values: map[string]string{}},
				Meta:    registry.Metadata{Values: map[string]string{}},
			},
		},
	}
	factoryResp, err := regCli.GetTransferFactory(ctx, factoryReq)
	if err != nil {
		return "", 0, fmt.Errorf("registry transfer-factory: %w", err)
	}
	emit(out, "transfer: factory", map[string]any{
		"factory_id":    factoryResp.FactoryID,
		"transfer_kind": factoryResp.TransferKind,
		"disclosed":     len(factoryResp.DisclosedContractsList()),
	})

	resp, err := exerciseV2TransferFactory(
		ctx, client, opts.From,
		factoryResp.FactoryID, transferArgs, factoryResp, gen,
	)
	if err != nil {
		return "", 0, fmt.Errorf("exercise TransferFactory_Transfer: %w", err)
	}
	instructionID := findCreatedInstructionID(resp, gen)
	emit(out, "transfer: submitted", map[string]any{
		"transfer_instruction_id": instructionID,
		"update_id":               resp.GetTransaction().GetUpdateId(),
	})
	return instructionID, gen, nil
}

func runAcceptLive(ctx context.Context, out io.Writer, opts AcceptOptions) error {
	regBaseURL, regHost, err := resolveRegistryURL(opts.Instance, opts.RegistryURL)
	if err != nil {
		return err
	}
	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return err
	}
	defer cleanup()

	receiver := opts.Party
	if receiver == "" {
		receiver, err = pickActAsParty(ctx, client)
		if err != nil {
			return fmt.Errorf("resolve receiver party: %w", err)
		}
	}

	gen := opts.Gen
	if gen == 0 {
		gen, err = instructionGeneration(ctx, client, opts.TransferInstructionID, receiver)
		if err != nil {
			return fmt.Errorf("determine instruction generation: %w", err)
		}
	}

	regCli, err := registry.Dial(registry.DialOptions{
		BaseURL:    regBaseURL,
		HostHeader: regHost,
		Token:      registry.StaticToken(resolveRegistryToken(opts.Token, opts.Instance, opts.Role)),
		Version:    registryVersionSeg(gen),
	})
	if err != nil {
		return fmt.Errorf("dial registry: %w", err)
	}
	ctxResp, err := regCli.GetAcceptChoiceContext(ctx, opts.TransferInstructionID,
		registry.ChoiceContextRequest{Meta: map[string]string{}})
	if err != nil {
		return fmt.Errorf("registry accept choice-context: %w", err)
	}

	resp, err := exerciseV2AcceptInstruction(ctx, client, receiver, opts.TransferInstructionID, ctxResp, gen)
	if err != nil {
		return fmt.Errorf("exercise TransferInstruction_Accept: %w", err)
	}
	emit(out, "accept: submitted", map[string]any{
		"update_id": resp.GetTransaction().GetUpdateId(),
	})
	return nil
}

type holdingRef struct {
	ContractID string
	Owner      string
	Provider   string
	AccountID  string
	Admin      string
	Instrument string
	Amount     string
	Locked     bool
	Gen        Generation
}

func contractIDsOf(h []holdingRef) []string {
	out := make([]string, len(h))
	for i, x := range h {
		out[i] = x.ContractID
	}
	return out
}

func pickGeneration(h []holdingRef) Generation {
	for _, x := range h {
		if x.Gen != 0 {
			return x.Gen
		}
	}
	return genV2
}

func instructionGeneration(ctx context.Context, client *ledger.Client, instructionID, party string) (Generation, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	surfaces, err := discoverTokenSurfaces(ctx, client)
	if err != nil {
		return 0, err
	}
	if !surfaces.Any() {
		return 0, fmt.Errorf("no token-standard package known to this participant")
	}
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return 0, fmt.Errorf("ledger end: %w", err)
	}
	stream, err := client.ActiveContracts(ctx, ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat:    transferInstructionInterfaceFilter(surfaces, []string{party}),
	})
	if err != nil {
		return 0, fmt.Errorf("ACS query: %w", err)
	}
	for item := range stream {
		if item.Err != nil {
			return 0, fmt.Errorf("ACS stream: %w", item.Err)
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		created := entry.ActiveContract.GetCreatedEvent()
		if created == nil || created.GetContractId() != instructionID {
			continue
		}
		best := Generation(0)
		for _, iv := range created.GetInterfaceViews() {
			if g, ok := interfaceGeneration(iv.GetInterfaceId()); ok && g > best {
				best = g
			}
		}
		if best != 0 {
			return best, nil
		}
		return 0, fmt.Errorf("transfer instruction %s implements no known TransferInstruction interface", instructionID)
	}
	return 0, fmt.Errorf("transfer instruction %s not visible to %s — already settled, withdrawn, or wrong party", instructionID, party)
}

func listSenderHoldings(ctx context.Context, client *ledger.Client, sender, instrumentID string) ([]holdingRef, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	surfaces, err := discoverTokenSurfaces(ctx, client)
	if err != nil {
		return nil, err
	}
	if !surfaces.Any() {
		return nil, fmt.Errorf("no token-standard Holding package known to this participant")
	}
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return nil, fmt.Errorf("ledger end: %w", err)
	}
	stream, err := client.ActiveContracts(ctx, ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat:    holdingInterfaceFilter(surfaces, []string{sender}),
	})
	if err != nil {
		return nil, fmt.Errorf("ACS query: %w", err)
	}
	now := time.Now()
	var out []holdingRef
	for item := range stream {
		if item.Err != nil {
			return nil, fmt.Errorf("ACS stream: %w", item.Err)
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		created := entry.ActiveContract.GetCreatedEvent()
		if created == nil {
			continue
		}
		view, ok := extractBestHoldingView(created.GetInterfaceViews())
		if !ok || view.Owner != sender {
			continue
		}
		if instrumentID != "" && view.InstrumentID != instrumentID {
			continue
		}
		out = append(out, holdingRef{
			ContractID: created.GetContractId(),
			Owner:      view.Owner,
			Provider:   view.Provider,
			AccountID:  view.AccountID,
			Admin:      view.Admin,
			Instrument: view.InstrumentID,
			Amount:     view.Amount,
			Locked:     view.lockedAt(now),
			Gen:        view.Generation,
		})
	}
	return out, nil
}

func selectInputHoldings(holdings []holdingRef, amount string) ([]holdingRef, string, error) {
	target, ok := new(big.Rat).SetString(amount)
	if !ok {
		return nil, "", fmt.Errorf("amount %q is not a valid decimal", amount)
	}
	indexed := make([]holdingRef, len(holdings))
	copy(indexed, holdings)
	sort.Slice(indexed, func(i, j int) bool {
		a, _ := new(big.Rat).SetString(indexed[i].Amount)
		b, _ := new(big.Rat).SetString(indexed[j].Amount)
		return a.Cmp(b) < 0
	})
	sum, locked := new(big.Rat), new(big.Rat)
	var picked []holdingRef
	for _, h := range indexed {
		a, ok := new(big.Rat).SetString(h.Amount)
		if !ok {
			return nil, "", fmt.Errorf("holding amount %q is not a valid decimal", h.Amount)
		}
		if h.Locked {
			locked.Add(locked, a)
			continue
		}
		sum.Add(sum, a)
		picked = append(picked, h)
		if sum.Cmp(target) >= 0 {
			return picked, formatDecimalRat(sum, amount), nil
		}
	}
	if locked.Sign() > 0 {
		return nil, "", fmt.Errorf("sender has %s available (%s more is locked, for example by a pending transfer) but transfer needs %s",
			formatDecimalRat(sum, amount), formatDecimalRat(locked, amount), amount)
	}
	return nil, "", fmt.Errorf("sender has %s total but transfer needs %s",
		formatDecimalRat(sum, amount), amount)
}

func formatDecimalRat(r *big.Rat, like string) string {
	scale := decimalScale(like)
	if scale < 10 {
		scale = 10
	}
	return r.FloatString(scale)
}

func decimalScale(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			return len(s) - i - 1
		}
	}
	return 0
}

func inferAdminFromHoldings(h []holdingRef) string {
	for _, x := range h {
		if x.Admin != "" {
			return x.Admin
		}
	}
	return ""
}

func pickActAsParty(ctx context.Context, client *ledger.Client) (string, error) {
	parties, err := client.ResolveActAndReadParties(ctx)
	if err != nil {
		return "", err
	}
	if len(parties) == 0 {
		return "", errors.New("no ActAs party available on this JWT")
	}
	return parties[0], nil
}

func transferTimes() (time.Time, time.Time) {
	now := time.Now().UTC()
	return now, now.Add(24 * time.Hour)
}

func findCreatedInstructionID(resp *lapiv2.SubmitAndWaitForTransactionResponse, gen Generation) string {
	tx := resp.GetTransaction()
	if tx == nil {
		return ""
	}
	wantModule := transferInstructionModule(gen)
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
			if id.GetModuleName() == wantModule &&
				id.GetEntityName() == "TransferInstruction" {
				return created.GetContractId()
			}
		}
	}
	return ""
}
