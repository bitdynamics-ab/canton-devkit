package token

import (
	"context"
	"fmt"
	"math/big"
)

type TransferPlan struct {
	Instrument string      `json:"instrument"`
	From       string      `json:"from"`
	Amount     string      `json:"amount"`
	Inputs     []PlanInput `json:"inputs"`
	TotalInput string      `json:"total_input"`
	Change     string      `json:"change"`
	Sufficient bool        `json:"sufficient"`
	Shortfall  string      `json:"shortfall,omitempty"`
}

type PlanInput struct {
	ContractID string `json:"contract_id"`
	Amount     string `json:"amount"`
}

func RunTransferPlan(ctx context.Context, opts TransferOptions) (*TransferPlan, error) {
	if err := requireFields("transfer plan", "instance", opts.Instance, "instrument", opts.Instrument,
		"sender party", opts.From, "recipient party", opts.To, "amount", opts.Amount); err != nil {
		return nil, err
	}
	opts.Role = roleOrDefault(opts.Instance, opts.Role)
	aliases := aliasMapForInstance(opts.Instance)
	opts.From = ResolveAlias(aliases, opts.From)
	opts.To = ResolveAlias(aliases, opts.To)
	if err := validatePartyID("--from", opts.From); err != nil {
		return nil, err
	}
	if err := validatePartyID("--to", opts.To); err != nil {
		return nil, err
	}
	if err := validateAmount("transfer", opts.Amount); err != nil {
		return nil, err
	}
	if opts.Endpoint == "" {
		var err error
		if opts.Endpoint, err = opts.Endpoints.find(opts.Role); err != nil {
			return nil, err
		}
	}
	if opts.Endpoint == "" {
		return nil, unresolvedLedgerEndpoint(opts.Instance, opts.Role)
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
	conn, err := submitConnForParty(conn, opts.Instance, opts.From)
	if err != nil {
		return nil, err
	}
	client, cleanup, err := dialLedger(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	holdings, err := listSenderHoldings(ctx, client, opts.From, ref.InstrumentID)
	if err != nil {
		return nil, fmt.Errorf("list sender holdings: %w", err)
	}

	plan := &TransferPlan{
		Instrument: ref.InstrumentID,
		From:       opts.From,
		Amount:     opts.Amount,
	}
	picked, total, selErr := selectInputHoldings(holdings, opts.Amount)
	if selErr != nil {
		var have big.Float
		for _, h := range holdings {
			if h.Locked {
				continue
			}
			a, _ := new(big.Float).SetString(h.Amount)
			have.Add(&have, a)
		}
		want, _ := new(big.Float).SetString(opts.Amount)
		short := new(big.Float).Sub(want, &have)
		plan.TotalInput = have.Text('f', 10)
		plan.Sufficient = false
		plan.Shortfall = short.Text('f', 10)
		return plan, nil
	}
	for _, h := range picked {
		plan.Inputs = append(plan.Inputs, PlanInput{ContractID: h.ContractID, Amount: h.Amount})
	}
	plan.TotalInput = total
	plan.Sufficient = true
	t, _ := new(big.Float).SetString(total)
	a, _ := new(big.Float).SetString(opts.Amount)
	plan.Change = new(big.Float).Sub(t, a).Text('f', 10)
	return plan, nil
}
