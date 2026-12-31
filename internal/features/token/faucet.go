package token

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/vhost"
)

var ErrNoFaucetSource = errors.New("no party can fund the faucet")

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

	Endpoints endpointLookup
}

func defaultFaucetSource(ctx context.Context, opts FaucetOptions) (string, error) {
	fallback := roleOrDefault(opts.Instance, opts.Role)
	endpoint := opts.Endpoint
	if endpoint == "" {
		var err error
		if endpoint, err = opts.Endpoints.find(opts.Role); err != nil {
			return "", err
		}
	}
	if endpoint == "" {
		return fallback, nil
	}
	ref := instrumentRefOrRaw(opts.Instance, opts.Instrument)
	sum, err := RunInstrumentSummary(ctx, BalanceOptions{
		Instance: opts.Instance, Role: roleOrDefault(opts.Instance, opts.Role), Insecure: opts.Insecure,
		Endpoint: endpoint, Instrument: ref.InstrumentID,
	})
	if err != nil {
		return fallback, nil
	}
	for _, h := range sum.Holders {
		if r, ok := new(big.Rat).SetString(zeroIfEmpty(h.Balance)); ok && r.Sign() > 0 {
			return h.Party, nil
		}
	}
	return "", noFaucetSourceError(opts, ref)
}

func noFaucetSourceError(opts FaucetOptions, ref registry.TokenRef) error {
	role := roleOrDefault(opts.Instance, opts.Role)
	if ref.InstrumentID != amuletSymbol {
		return fmt.Errorf("%w: no party on %s holds %s yet. Mint some with `localnet token mint`, then run the faucet again",
			ErrNoFaucetSource, role, opts.Instrument)
	}
	return fmt.Errorf("%w: no party on %s holds Amulet yet. Tap some in the %s, then run the faucet again",
		ErrNoFaucetSource, role, describeWallet(opts.Instance, role))
}

func describeWallet(instance, role string) string {
	name := role + " wallet"
	state, err := registry.Read(instance)
	if err != nil {
		return name
	}
	p, err := participants.Resolve(state, role)
	if err != nil || !p.HasWalletUI || state.Ports[p.UIPortKey] == 0 {
		return name
	}
	return fmt.Sprintf("%s (http://%s:%d)", name,
		vhost.RoleHost(vhost.ServiceWallet, p.Name, instance), state.Ports[p.UIPortKey])
}

func RunFaucet(ctx context.Context, out io.Writer, opts FaucetOptions) error {
	if err := requireFields("faucet", "instance", opts.Instance, "instrument", opts.Instrument,
		"recipient party", opts.To, "amount", opts.Amount); err != nil {
		return err
	}
	source := opts.Source
	if source == "" {
		var err error
		if source, err = defaultFaucetSource(ctx, opts); err != nil {
			return err
		}
	}
	return RunTransfer(ctx, out, TransferOptions{
		Instance:    opts.Instance,
		Instrument:  opts.Instrument,
		From:        source,
		To:          opts.To,
		Amount:      opts.Amount,
		AutoAccept:  true,
		Endpoint:    opts.Endpoint,
		Endpoints:   opts.Endpoints,
		Token:       opts.Token,
		Role:        opts.Role,
		Insecure:    opts.Insecure,
		RegistryURL: opts.RegistryURL,
	})
}
