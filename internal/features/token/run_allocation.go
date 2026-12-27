package token

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type AllocationOptions struct {
	Instance           string
	Instrument         string
	From               string
	To                 string
	Amount             string
	Executor           string
	SettlementDeadline string
	Committed          bool

	Endpoint    string
	Token       string
	Role        string
	Insecure    bool
	RegistryURL string

	Endpoints endpointLookup
}

type AllocationActionOptions struct {
	Instance     string
	AllocationID string
	Party        string

	Endpoint    string
	Token       string
	Role        string
	Insecure    bool
	RegistryURL string

	Endpoints endpointLookup
}

type ListAllocationsOptions struct {
	Instance string
	Party    string

	Endpoint string
	Token    string
	Role     string
	Insecure bool
}

func RunAllocate(ctx context.Context, out io.Writer, opts AllocationOptions) (string, error) {
	if err := requireFields("allocate", "instance", opts.Instance, "instrument", opts.Instrument,
		"sender party", opts.From, "receiver party", opts.To, "amount", opts.Amount); err != nil {
		return "", err
	}
	aliases := aliasMapForInstance(opts.Instance)
	opts.From = ResolveAlias(aliases, opts.From)
	opts.To = ResolveAlias(aliases, opts.To)
	opts.Executor = ResolveAlias(aliases, opts.Executor)
	if err := validatePartyID("--from", opts.From); err != nil {
		return "", err
	}
	if err := validatePartyID("--to", opts.To); err != nil {
		return "", err
	}
	if err := validateAmount("allocate", opts.Amount); err != nil {
		return "", err
	}
	if opts.Endpoint == "" {
		emit(out, "allocate", map[string]any{
			"from": opts.From, "to": opts.To, "amount": opts.Amount,
		})
		return "", ErrNeedsV2LocalNet
	}
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	if opts.Executor == "" {
		opts.Executor = opts.From
	}

	deadline, err := parseSettlementDeadline(opts.SettlementDeadline)
	if err != nil {
		return "", err
	}

	ref := instrumentRefOrRaw(opts.Instance, opts.Instrument)

	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,

		Endpoints: opts.Endpoints,
	}
	conn, err = announceSubmitConn(out, "allocate", "authorizer", conn, opts.Instance, opts.From)
	if err != nil {
		return "", err
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return "", err
	}
	defer cleanup()
	ledgers := newValidatorClients(conn, client)
	defer ledgers.close()

	holdings, err := listSenderHoldings(ctx, client, opts.From, ref.InstrumentID)
	if err != nil {
		return "", fmt.Errorf("list authorizer holdings: %w", err)
	}
	picked, total, err := selectInputHoldings(holdings, opts.Amount)
	if err != nil {
		return "", err
	}
	emit(out, "allocate: selected", map[string]any{
		"input_count": len(picked), "total_input": total, "amount": opts.Amount,
	})

	admin := ref.IssuerParty
	if admin == "" {
		admin = inferAdminFromHoldings(holdings)
	}
	if admin == "" {
		return "", fmt.Errorf("could not determine instrument admin party — pass an instrument with a recorded issuer or rely on at least one holding being present for the authorizer")
	}

	authorizer := authorizerAccountFromHoldings(picked, opts.From)

	now := time.Now().UTC()
	settlement := registry.SettlementInfo{
		Executors: []string{opts.Executor},
		ID:        newSettlementID(),
		Meta:      registry.Metadata{Values: map[string]string{}},
	}
	spec := registry.AllocationSpecification{
		Admin:      admin,
		Authorizer: authorizer,
		TransferLegSides: []registry.TransferLegSide{{
			TransferLegID: "leg0",
			Side:          "SenderSide",
			Otherside:     registry.NewOwnedAccount(opts.To),
			Amount:        opts.Amount,
			InstrumentID:  ref.InstrumentID,
			Meta:          registry.Metadata{Values: map[string]string{}},
		}},
		SettlementDeadline: deadline,
		Committed:          opts.Committed,
		Meta:               registry.Metadata{Values: map[string]string{}},
	}
	choiceArgs := registry.AllocationFactoryChoiceArgs{
		Settlement:       settlement,
		Allocation:       spec,
		RequestedAt:      now,
		InputHoldingCids: contractIDsOf(picked),
		Actors:           accountPartiesOf(admin, opts.From, authorizerProvider(picked)),
		ExtraArgs: registry.ExtraArgs{
			Context: registry.Metadata{Values: map[string]string{}},
			Meta:    registry.Metadata{Values: map[string]string{}},
		},
	}

	tokenRules, issuerConn, err := ledgers.tokenRules(ctx, conn, admin)
	if err != nil {
		return "", err
	}
	tokenRulesCID := tokenRules.GetContractId()

	var accountConfigCIDs []string
	if p := authorizerProvider(picked); p != "" {
		cid, cerr := findOrCreateAccountConfig(ctx, client, admin, opts.From, p)
		if cerr != nil {
			return "", fmt.Errorf("ensure authorizer account config: %w", cerr)
		}
		accountConfigCIDs = []string{cid}
	}

	authorizerParties := accountPartiesOf(admin, opts.From, authorizerProvider(picked))
	factoryActAs := dedupParties(append(append([]string{}, authorizerParties...), admin))
	var disclosed []*lapiv2.DisclosedContract
	if issuerConn.Endpoint != conn.Endpoint {
		factoryActAs = authorizerParties
		disclosed = []*lapiv2.DisclosedContract{tokenRules}
	}

	emit(out, "allocate: factory", map[string]any{
		"factory_id": tokenRulesCID,
		"admin":      admin,
		"committed":  opts.Committed,
	})

	resp, err := exerciseAllocationFactoryOnLedger(ctx, client, factoryActAs, tokenRulesCID, accountConfigCIDs, choiceArgs, disclosed)
	if err != nil {
		return "", fmt.Errorf("exercise AllocationFactory_Allocate: %w", err)
	}
	id, finalized, ok := findCreatedAllocationID(resp)
	if !ok {
		return "", fmt.Errorf("AllocationFactory_Allocate produced no Allocation or AllocationInstruction contract")
	}
	emit(out, "allocate: submitted", map[string]any{
		"allocation_id": id,
		"finalized":     finalized,
		"update_id":     resp.GetTransaction().GetUpdateId(),
	})
	return id, nil
}

func RunListAllocations(ctx context.Context, opts ListAllocationsOptions) ([]types.AllocationSummary, error) {
	if opts.Endpoint == "" {
		return nil, ErrNeedsV2LocalNet
	}
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	party := ResolveAlias(aliasMapForInstance(opts.Instance), opts.Party)

	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,
	}
	client, cleanup, err := dialLedgerFn(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return nil, fmt.Errorf("ledger end: %w", err)
	}
	var parties []string
	if party != "" {
		parties = []string{party}
	}
	stream, err := client.ActiveContracts(ctx, ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat:    allocationInterfaceFilter(parties),
	})
	if err != nil {
		return nil, fmt.Errorf("ACS query: %w", err)
	}
	out := make([]types.AllocationSummary, 0)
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
		av, ok := extractAllocationView(created.GetInterfaceViews())
		if !ok {
			continue
		}
		if party != "" && av.Authorizer != party {
			continue
		}
		out = append(out, types.AllocationSummary{
			ContractID:   created.GetContractId(),
			Status:       types.AllocationStatusReady,
			SettlementID: av.SettlementID,
			Authorizer:   av.Authorizer,
			LegCount:     av.LegCount,
			Committed:    av.Committed,
		})
	}
	return out, nil
}

func RunAllocationWithdraw(ctx context.Context, out io.Writer, opts AllocationActionOptions) error {
	return runAllocationAction(ctx, out, opts, "withdraw", "Allocation_Withdraw")
}

func RunAllocationCancel(ctx context.Context, out io.Writer, opts AllocationActionOptions) error {
	return runAllocationAction(ctx, out, opts, "cancel", "Allocation_Cancel")
}

func runAllocationAction(ctx context.Context, out io.Writer, opts AllocationActionOptions, verb, choice string) error {
	if err := requireFields(verb, "instance", opts.Instance, "allocation id", opts.AllocationID); err != nil {
		return err
	}
	if opts.Endpoint == "" {
		emit(out, verb, map[string]any{"allocation_id": opts.AllocationID})
		return ErrNeedsV2LocalNet
	}
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	opts.Party = ResolveAlias(aliasMapForInstance(opts.Instance), opts.Party)

	conn := LedgerConn{
		Endpoint: opts.Endpoint,
		Token:    opts.Token,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     opts.Role,

		Endpoints: opts.Endpoints,
	}
	conn, err := submitConnForParty(conn, opts.Instance, opts.Party)
	if err != nil {
		return err
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return err
	}
	defer cleanup()
	ledgers := newValidatorClients(conn, client)
	defer ledgers.close()

	if err := awaitContract(ctx, client, conn.Role, opts.AllocationID); err != nil {
		return fmt.Errorf("look up allocation %s: %w", opts.AllocationID, err)
	}
	av, err := findAllocationView(ctx, client, opts.AllocationID)
	if err != nil {
		return fmt.Errorf("look up allocation %s: %w", opts.AllocationID, err)
	}
	admin := av.Admin
	if admin == "" {
		return fmt.Errorf("allocation %s view carries no admin — cannot resolve TokenRules", opts.AllocationID)
	}

	tokenRules, issuerConn, err := ledgers.tokenRules(ctx, conn, admin)
	if err != nil {
		return err
	}
	tokenRulesCID := tokenRules.GetContractId()

	var accountConfigCIDs []string
	if av.AuthorizerProvider != "" {
		cid, cerr := findOrCreateAccountConfig(ctx, client, admin, av.Authorizer, av.AuthorizerProvider)
		if cerr != nil {
			return fmt.Errorf("ensure authorizer account config: %w", cerr)
		}
		accountConfigCIDs = []string{cid}
	}

	var actors []string
	actor := "authorizer"
	switch choice {
	case "Allocation_Cancel":
		actor = "executor"
		actors = av.Executors
	default:
		actors = accountPartiesOf(admin, av.Authorizer, av.AuthorizerProvider)
	}
	if len(actors) == 0 {
		return fmt.Errorf("%s: allocation %s view carries no %s actors", verb, opts.AllocationID, verb)
	}

	submit, err := announceSubmitConn(out, verb, actor, conn, opts.Instance, actors[0])
	if err != nil {
		return err
	}
	submitClient, err := ledgers.client(ctx, submit)
	if err != nil {
		return fmt.Errorf("dial the %s's validator %s: %w", actor, submit.Role, err)
	}
	if submit.Endpoint != conn.Endpoint {
		if err := awaitContract(ctx, submitClient, submit.Role, opts.AllocationID); err != nil {
			return err
		}
	}
	actAs := dedupParties(append(append([]string{}, actors...), admin))
	var disclosed []*lapiv2.DisclosedContract
	authorizerConn, err := connForParty(submit, opts.Instance, av.Authorizer)
	if err != nil {
		return err
	}
	if issuerConn.Endpoint != submit.Endpoint || authorizerConn.Endpoint != submit.Endpoint {
		authorizerClient, err := ledgers.client(ctx, authorizerConn)
		if err != nil {
			return fmt.Errorf("dial the authorizer's validator %s: %w", authorizerConn.Role, err)
		}
		disclosed, err = discloseWithRules(ctx, tokenRules, authorizerClient, av.Authorizer, append(av.LockedHoldings, accountConfigCIDs...))
		if err != nil {
			return err
		}
		actAs = actors
	}

	emit(out, verb+": exercising", map[string]any{
		"allocation_id": opts.AllocationID,
		"admin":         admin,
		"actors":        actors,
	})

	resp, err := exerciseAllocationChoice(ctx, submitClient, actAs, opts.AllocationID, choice, actors, tokenRulesCID, accountConfigCIDs, disclosed)
	if err != nil {
		return fmt.Errorf("exercise %s: %w", choice, err)
	}
	emit(out, verb+": submitted", map[string]any{
		"allocation_id": opts.AllocationID,
		"update_id":     resp.GetTransaction().GetUpdateId(),
	})
	return nil
}

func findAllocationView(ctx context.Context, client *ledger.Client, allocationID string) (allocationView, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return allocationView{}, fmt.Errorf("ledger end: %w", err)
	}
	stream, err := client.ActiveContracts(ctx, ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat:    allocationInterfaceFilter(nil),
	})
	if err != nil {
		return allocationView{}, fmt.Errorf("ACS query: %w", err)
	}
	for item := range stream {
		if item.Err != nil {
			return allocationView{}, fmt.Errorf("ACS stream: %w", item.Err)
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		created := entry.ActiveContract.GetCreatedEvent()
		if created == nil || created.GetContractId() != allocationID {
			continue
		}
		av, ok := extractAllocationView(created.GetInterfaceViews())
		if !ok {
			return allocationView{}, fmt.Errorf("allocation %s has no parseable Allocation view", allocationID)
		}
		return av, nil
	}
	return allocationView{}, fmt.Errorf("allocation %s not found in active contracts (already settled/withdrawn, or not visible to this party)", allocationID)
}

func authorizerAccountFromHoldings(picked []holdingRef, from string) registry.Account {
	if len(picked) == 0 {
		return registry.NewOwnedAccount(from)
	}
	h := picked[0]
	owner := h.Owner
	if owner == "" {
		owner = from
	}
	acct := registry.Account{Owner: &owner, ID: h.AccountID}
	if h.Provider != "" {
		p := h.Provider
		acct.Provider = &p
	}
	return acct
}

func authorizerProvider(picked []holdingRef) string {
	if len(picked) == 0 {
		return ""
	}
	return picked[0].Provider
}

func newSettlementID() string {
	id, err := newCommandID()
	if err != nil {
		return "settlement-fallback"
	}
	return "settlement-" + id
}

func parseSettlementDeadline(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		t := time.Now().UTC().Add(d)
		return &t, nil
	}
	return nil, fmt.Errorf("--settlement-deadline %q is neither an RFC3339 timestamp nor a duration (e.g. 1h, 30m)", s)
}

type allocationView struct {
	SettlementID string
	Authorizer   string
	Admin        string
	LegCount     int
	Committed    bool

	AuthorizerProvider string
	AuthorizerID       string
	Executors          []string
	LockedHoldings     []string
}

func allocationInterfaceFilter(parties []string) *lapiv2.EventFormat {
	filter := &lapiv2.Filters{Cumulative: []*lapiv2.CumulativeFilter{
		interfaceFilterEntry(AllocationInterfaceV2),
	}}
	if len(parties) == 0 {
		return &lapiv2.EventFormat{FiltersForAnyParty: filter, Verbose: true}
	}
	byParty := make(map[string]*lapiv2.Filters, len(parties))
	for _, p := range parties {
		byParty[p] = filter
	}
	return &lapiv2.EventFormat{FiltersByParty: byParty, Verbose: true}
}

func extractAllocationView(views []*lapiv2.InterfaceView) (allocationView, bool) {
	for _, iv := range views {
		id := iv.GetInterfaceId()
		if id == nil || id.GetEntityName() != "Allocation" {
			continue
		}
		if iv.ViewValue == nil {
			continue
		}
		out := allocationView{}
		walkAllocationFields(iv.ViewValue.Fields, &out)
		if out.Authorizer == "" && out.SettlementID == "" && out.LegCount == 0 {
			continue
		}
		return out, true
	}
	return allocationView{}, false
}

func walkAllocationFields(fields []*lapiv2.RecordField, out *allocationView) {
	for _, f := range fields {
		switch f.Label {
		case "allocation":
			if rec := recordOf(f.Value); rec != nil {
				walkAllocationFields(rec.Fields, out)
			}
		case "holdingCids":
			for _, e := range listElems(f.Value) {
				if cid := e.GetContractId(); cid != "" {
					out.LockedHoldings = append(out.LockedHoldings, cid)
				}
			}
		case "admin":
			out.Admin = partyOf(f.Value)
		case "authorizer":
			if rec := recordOf(f.Value); rec != nil {
				for _, af := range rec.Fields {
					switch af.Label {
					case "owner":
						out.Authorizer = optionalPartyOf(af.Value)
					case "provider":
						out.AuthorizerProvider = optionalPartyOf(af.Value)
					case "id":
						out.AuthorizerID = textOf(af.Value)
					}
				}
			} else {
				if p := partyOf(f.Value); p != "" {
					out.Authorizer = p
				}
			}
		case "transferLegSides":
			out.LegCount = listLen(f.Value)
		case "committed":
			out.Committed = boolOf(f.Value)
		case "settlement":
			if rec := recordOf(f.Value); rec != nil {
				for _, sf := range rec.Fields {
					switch sf.Label {
					case "settlementRef":
						if rref := recordOf(sf.Value); rref != nil {
							for _, rf := range rref.Fields {
								if rf.Label == "id" {
									out.SettlementID = textOf(rf.Value)
								}
							}
						}
					case "executors":
						for _, e := range listElems(sf.Value) {
							if p := partyOf(e); p != "" {
								out.Executors = append(out.Executors, p)
							}
						}
					}
				}
			}
		case "settlementId":
			out.SettlementID = textOf(f.Value)
		}
	}
}

func boolOf(v *lapiv2.Value) bool {
	if v == nil {
		return false
	}
	if b, ok := v.Sum.(*lapiv2.Value_Bool); ok {
		return b.Bool
	}
	return false
}
