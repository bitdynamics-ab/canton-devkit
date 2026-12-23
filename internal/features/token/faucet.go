package token

import (
	"context"
	"io"
	"math/big"
)

type FaucetOptions struct {
	Instance   string
	Instrument string
	To         string
	Amount     string
	Source     string

	Endpoint    string
	Token       string
	Role        string
	Insecure    bool
	RegistryURL string
}

func defaultFaucetSource(ctx context.Context, opts FaucetOptions) string {
	fallback := roleOrDefault(opts.Instance, opts.Role)
	endpoint := opts.Endpoint
	if endpoint == "" {
		endpoint = ResolveLedgerEndpoint(opts.Instance, roleOrDefault(opts.Instance, opts.Role))
	}
	if endpoint == "" {
		return fallback
	}
	ref := instrumentRefOrRaw(opts.Instance, opts.Instrument)
	sum, err := RunInstrumentSummary(ctx, BalanceOptions{
		Instance: opts.Instance, Role: roleOrDefault(opts.Instance, opts.Role), Insecure: opts.Insecure,
		Endpoint: endpoint, Instrument: ref.InstrumentID,
	})
	if err != nil {
		return fallback
	}
	for _, h := range sum.Holders {
		if r, ok := new(big.Rat).SetString(zeroIfEmpty(h.Balance)); ok && r.Sign() > 0 {
			return h.Party
		}
	}
	return fallback
}

func RunFaucet(ctx context.Context, out io.Writer, opts FaucetOptions) error {
	if err := requireFields("faucet", "instance", opts.Instance, "instrument", opts.Instrument,
		"recipient party", opts.To, "amount", opts.Amount); err != nil {
		return err
	}
	source := opts.Source
	if source == "" {
		source = defaultFaucetSource(ctx, opts)
	}
	return RunTransfer(ctx, out, TransferOptions{
		Instance:    opts.Instance,
		Instrument:  opts.Instrument,
		From:        source,
		To:          opts.To,
		Amount:      opts.Amount,
		AutoAccept:  true,
		Endpoint:    opts.Endpoint,
		Token:       opts.Token,
		Role:        opts.Role,
		Insecure:    opts.Insecure,
		RegistryURL: opts.RegistryURL,
	})
}
