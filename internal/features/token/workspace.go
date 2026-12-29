package token

import (
	"context"
	"fmt"
	"math/big"
	"sort"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

type HoldingContract struct {
	ContractID   string     `json:"contract_id"`
	Party        string     `json:"party"`
	Admin        string     `json:"admin"`
	InstrumentID string     `json:"instrument_id"`
	Amount       string     `json:"amount"`
	Locked       bool       `json:"locked"`
	Gen          Generation `json:"-"`
}

type InstrumentRef struct {
	Admin        string `json:"admin"`
	InstrumentID string `json:"instrument_id"`
	Name         string `json:"name,omitempty"`
	Symbol       string `json:"symbol,omitempty"`
	Decimals     int    `json:"decimals,omitempty"`
	Standard     string `json:"standard,omitempty"`
	Generation   string `json:"generation,omitempty"`
	OnLedger     bool   `json:"on_ledger"`
}

const maxWorkspaceScan = 10_000

type Workspace struct {
	Parties     []string          `json:"parties"`
	Instruments []InstrumentRef   `json:"instruments"`
	Holdings    []HoldingContract `json:"holdings"`
	Truncated   bool              `json:"truncated,omitempty"`
}

func scanWorkspace(ctx context.Context, opts BalanceOptions) (*Workspace, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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

	parties, err := resolveReadableParties(ctx, client, opts.Instance, opts.Role)
	if err != nil {
		return nil, err
	}
	if len(parties) == 0 {
		return &Workspace{}, nil
	}

	surfaces, err := discoverTokenSurfaces(ctx, client)
	if err != nil {
		return nil, err
	}
	if !surfaces.Any() {
		return nil, fmt.Errorf("instance %q has no token-standard Holding package (neither V1 nor V2) — token operations are unavailable", opts.Instance)
	}

	end, err := client.LedgerEnd(ctx)
	if err != nil {
		return nil, fmt.Errorf("ledger end: %w", err)
	}
	stream, err := client.ActiveContracts(ctx, ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat:    holdingInterfaceFilter(surfaces, parties),
	})
	if err != nil {
		return nil, fmt.Errorf("ACS query: %w", err)
	}

	var holdings []HoldingContract
	var scanned int
	var truncated bool
	for item := range stream {
		if item.Err != nil {
			return nil, fmt.Errorf("ACS stream: %w", item.Err)
		}
		scanned++
		if scanned > maxWorkspaceScan {
			truncated = true
			break
		}
		entry, ok := item.Value.ContractEntry.(*lapiv2.GetActiveContractsResponse_ActiveContract)
		if !ok {
			continue
		}
		ce := entry.ActiveContract.GetCreatedEvent()
		if ce == nil {
			continue
		}
		if view, ok := extractBestHoldingView(ce.GetInterfaceViews()); ok {
			holdings = append(holdings, HoldingContract{
				ContractID:   ce.GetContractId(),
				Party:        view.Owner,
				Admin:        view.Admin,
				InstrumentID: view.InstrumentID,
				Amount:       view.Amount,
				Locked:       view.Locked,
				Gen:          view.Generation,
			})
		}
	}

	ws := &Workspace{
		Parties:     sortedUnique(partiesOf(holdings, parties)),
		Holdings:    holdings,
		Instruments: instrumentsFromHoldings(holdings, opts.Instance),
		Truncated:   truncated,
	}
	return ws, nil
}

func instrumentsFromHoldings(holdings []HoldingContract, instance string) []InstrumentRef {
	var recorded map[string]registry.TokenRef
	if state, err := registry.Read(instance); err == nil {
		recorded = state.Tokens
	}
	return mergeInstruments(holdings, recorded)
}

func mergeInstruments(holdings []HoldingContract, recorded map[string]registry.TokenRef) []InstrumentRef {
	seen := map[string]*InstrumentRef{}
	gen := map[string]Generation{}
	order := []string{}
	keyOf := func(admin, inst string) string { return admin + "\x00" + inst }

	for _, h := range holdings {
		k := keyOf(h.Admin, h.InstrumentID)
		if _, ok := seen[k]; !ok {
			seen[k] = &InstrumentRef{Admin: h.Admin, InstrumentID: h.InstrumentID, OnLedger: true}
			order = append(order, k)
		}
		if h.Gen > gen[k] {
			gen[k] = h.Gen
		}
	}

	for _, ref := range recorded {
		matched := false
		for _, k := range order {
			ir := seen[k]
			if ir.InstrumentID == ref.InstrumentID || ir.InstrumentID == ref.Symbol {
				ir.Name = ref.Name
				ir.Symbol = ref.Symbol
				ir.Decimals = ref.Decimals
				matched = true
			}
		}
		if matched {
			continue
		}
		k := keyOf(ref.IssuerParty, ref.InstrumentID)
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = &InstrumentRef{
			Admin:        ref.IssuerParty,
			InstrumentID: ref.InstrumentID,
			Name:         ref.Name,
			Symbol:       ref.Symbol,
			Decimals:     ref.Decimals,
			OnLedger:     ref.Status == "on-ledger",
		}
		gen[k] = genV2
		order = append(order, k)
	}

	out := make([]InstrumentRef, 0, len(order))
	for _, k := range order {
		ir := seen[k]
		if ir.Symbol == "" {
			ir.Symbol = ir.InstrumentID
		}
		ir.Standard = standardFor(gen[k], ir.InstrumentID)
		ir.Generation = gen[k].String()
		out = append(out, *ir)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out
}

func standardFor(gen Generation, instrumentID string) string {
	if instrumentID == "Amulet" {
		return "Splice Amulet"
	}
	if gen == genV1 {
		return "Token Standard V1 (CIP-0056)"
	}
	return "Token Standard V2 (CIP-0112)"
}

type MatrixCell struct {
	Party        string `json:"party"`
	InstrumentID string `json:"instrument_id"`
	Amount       string `json:"amount"`
}

type BalanceMatrix struct {
	Parties     []string        `json:"parties"`
	Instruments []InstrumentRef `json:"instruments"`
	Cells       []MatrixCell    `json:"cells"`
	Totals      []MatrixCell    `json:"totals"`
	Truncated   bool            `json:"truncated,omitempty"`
}

func buildMatrix(ws *Workspace) *BalanceMatrix {
	type key struct{ party, inst string }
	sums := map[key]string{}
	totals := map[string]string{}
	for _, h := range ws.Holdings {
		k := key{h.Party, h.InstrumentID}
		if s, err := addDecimal(sums[k], h.Amount); err == nil {
			sums[k] = s
		}
		if s, err := addDecimal(totals[h.InstrumentID], h.Amount); err == nil {
			totals[h.InstrumentID] = s
		}
	}
	cells := make([]MatrixCell, 0, len(sums))
	for k, v := range sums {
		cells = append(cells, MatrixCell{Party: k.party, InstrumentID: k.inst, Amount: v})
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].Party != cells[j].Party {
			return cells[i].Party < cells[j].Party
		}
		return cells[i].InstrumentID < cells[j].InstrumentID
	})
	tot := make([]MatrixCell, 0, len(totals))
	for inst, v := range totals {
		tot = append(tot, MatrixCell{InstrumentID: inst, Amount: v})
	}
	sort.Slice(tot, func(i, j int) bool { return tot[i].InstrumentID < tot[j].InstrumentID })
	return &BalanceMatrix{
		Parties:     ws.Parties,
		Instruments: ws.Instruments,
		Cells:       cells,
		Totals:      tot,
		Truncated:   ws.Truncated,
	}
}

func partiesOf(holdings []HoldingContract, base []string) []string {
	set := map[string]struct{}{}
	for _, p := range base {
		set[p] = struct{}{}
	}
	for _, h := range holdings {
		if h.Party != "" {
			set[h.Party] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	return out
}

func sortedUnique(in []string) []string {
	set := map[string]struct{}{}
	for _, s := range in {
		set[s] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func RunBalanceMatrix(ctx context.Context, opts BalanceOptions) (*BalanceMatrix, error) {
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	if opts.Endpoint == "" {
		opts.Endpoint = ResolveLedgerEndpoint(opts.Instance, opts.Role)
		if opts.Endpoint == "" {
			return nil, fmt.Errorf("instance %q has no reachable participant ledger port — is it running? run localnet up %s, or pass --endpoint host:port", opts.Instance, opts.Instance)
		}
	}
	ws, err := scanWorkspace(ctx, opts)
	if err != nil {
		return nil, err
	}
	return buildMatrix(ws), nil
}

func RunWorkspaceHoldings(ctx context.Context, opts BalanceOptions) ([]HoldingContract, error) {
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	ws, err := scanWorkspace(ctx, opts)
	if err != nil {
		return nil, err
	}
	out := make([]HoldingContract, 0, len(ws.Holdings))
	for _, h := range ws.Holdings {
		if opts.Party != "" && h.Party != opts.Party {
			continue
		}
		if opts.Instrument != "" && h.InstrumentID != opts.Instrument {
			continue
		}
		out = append(out, h)
	}
	return out, nil
}

func RunInstruments(ctx context.Context, opts BalanceOptions) ([]InstrumentRef, error) {
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	ws, err := scanWorkspace(ctx, opts)
	if err != nil {
		return nil, err
	}
	return ws.Instruments, nil
}

type HolderRow struct {
	Party         string `json:"party"`
	Balance       string `json:"balance"`
	ContractCount int    `json:"contract_count"`
	PctOfSupply   string `json:"pct_of_supply"`
}

type InstrumentSummary struct {
	InstrumentID   string      `json:"instrument_id"`
	Admin          string      `json:"admin"`
	TotalSupply    string      `json:"total_supply"`
	DeclaredSupply string      `json:"declared_supply,omitempty"`
	HolderCount    int         `json:"holder_count"`
	ContractCount  int         `json:"contract_count"`
	Holders        []HolderRow `json:"holders"`
}

func RunInstrumentSummary(ctx context.Context, opts BalanceOptions) (*InstrumentSummary, error) {
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	ws, err := scanWorkspace(ctx, opts)
	if err != nil {
		return nil, err
	}
	sum := summarizeInstrument(ws, opts.Instrument)
	sum.DeclaredSupply = declaredSupply(opts.Instance, opts.Instrument)
	return sum, nil
}

func declaredSupply(instance, instrumentID string) string {
	if instance == "" || instrumentID == "" {
		return ""
	}
	state, err := registry.Read(instance)
	if err != nil {
		return ""
	}
	for _, ref := range state.Tokens {
		if ref.InstrumentID == instrumentID || ref.Symbol == instrumentID {
			return ref.InitialSupply
		}
	}
	return ""
}

func summarizeInstrument(ws *Workspace, instrumentID string) *InstrumentSummary {
	bal := map[string]string{}
	cnt := map[string]int{}
	var admin string
	total := ""
	order := []string{}
	for _, h := range ws.Holdings {
		if h.InstrumentID != instrumentID {
			continue
		}
		admin = h.Admin
		if _, seen := bal[h.Party]; !seen {
			order = append(order, h.Party)
		}
		if s, err := addDecimal(bal[h.Party], h.Amount); err == nil {
			bal[h.Party] = s
		}
		cnt[h.Party]++
		if s, err := addDecimal(total, h.Amount); err == nil {
			total = s
		}
	}
	totalF, _ := new(big.Float).SetString(zeroIfEmpty(total))
	holders := make([]HolderRow, 0, len(order))
	for _, p := range order {
		holders = append(holders, HolderRow{
			Party:         p,
			Balance:       bal[p],
			ContractCount: cnt[p],
			PctOfSupply:   pctOf(bal[p], totalF),
		})
	}
	sort.Slice(holders, func(i, j int) bool {
		a, _ := new(big.Float).SetString(zeroIfEmpty(holders[i].Balance))
		b, _ := new(big.Float).SetString(zeroIfEmpty(holders[j].Balance))
		return a.Cmp(b) > 0
	})
	return &InstrumentSummary{
		InstrumentID:  instrumentID,
		Admin:         admin,
		TotalSupply:   zeroIfEmpty(total),
		HolderCount:   len(order),
		ContractCount: countContracts(ws, instrumentID),
		Holders:       holders,
	}
}

func countContracts(ws *Workspace, instrumentID string) int {
	n := 0
	for _, h := range ws.Holdings {
		if h.InstrumentID == instrumentID {
			n++
		}
	}
	return n
}

func zeroIfEmpty(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func pctOf(balance string, total *big.Float) string {
	if total == nil || total.Sign() == 0 {
		return "0"
	}
	b, ok := new(big.Float).SetString(zeroIfEmpty(balance))
	if !ok {
		return "0"
	}
	pct := new(big.Float).Quo(b, total)
	pct.Mul(pct, big.NewFloat(100))
	return pct.Text('f', 1)
}
