package token

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type DemoOptions struct {
	Instance string
	Role     string
	Endpoint string
	Insecure bool

	Symbol        string
	Name          string
	Decimals      int
	InitialSupply string
	SeedAmount    string

	IssuerAlias string
	HolderAlias string

	endpoints endpointLookup
}

type DemoResult struct {
	Token  registry.TokenRef  `json:"token"`
	Issuer registry.PartyRef  `json:"issuer"`
	Holder *registry.PartyRef `json:"holder,omitempty"`
	Seeded bool               `json:"seeded"`
}

var (
	demoPartyNew  = RunPartyNew
	demoCreate    = RunCreate
	demoMint      = RunMint
	demoFaucet    = RunFaucet
	demoV2Capable = v2InstrumentCreateCapable
)

func RunDemo(ctx context.Context, out io.Writer, deps Deps, opts DemoOptions) (*DemoResult, error) {
	if opts.Instance == "" {
		return nil, fmt.Errorf("demo: instance is required")
	}
	opts.endpoints = deps.endpoints(ctx, opts.Instance)
	if opts.Endpoint == "" {
		var err error
		if opts.Endpoint, err = opts.endpoints.find(opts.Role); err != nil {
			return nil, err
		}
		if opts.Endpoint == "" {
			return nil, ErrNeedsV2LocalNet
		}
	}
	if demoV2Capable(opts.Instance) {
		return runDemoV2(ctx, out, deps, applyDemoDefaults(opts))
	}
	return runDemoV1(ctx, out, deps, applyDemoV1Defaults(opts))
}

func runDemoV2(ctx context.Context, out io.Writer, deps Deps, opts DemoOptions) (*DemoResult, error) {
	step := func(format string, a ...any) {
		if out != nil {
			_, _ = fmt.Fprintf(out, format+"\n", a...)
		}
	}

	step("Allocating issuer party %q…", opts.IssuerAlias)
	issuer, err := ensureDemoParty(ctx, deps, opts, opts.IssuerAlias)
	if err != nil {
		return nil, fmt.Errorf("demo: allocate issuer: %w", err)
	}

	step("Creating %s (supply %s, %d decimals)…", opts.Symbol, opts.InitialSupply, opts.Decimals)
	created, err := demoCreate(out, deps, CreateOptions{
		Instance:      opts.Instance,
		Name:          opts.Name,
		Symbol:        opts.Symbol,
		Decimals:      opts.Decimals,
		InitialSupply: opts.InitialSupply,
		Issuer:        issuer.PartyID,
		Endpoint:      opts.Endpoint,
		Role:          opts.Role,
		Insecure:      opts.Insecure,
	})
	if err != nil {
		if errors.Is(err, ErrSymbolInUse) {
			return nil, fmt.Errorf(
				"a demo token %q already exists on %q — open it on the Tokens screen, "+
					"or relaunch with a different --symbol (%w)",
				opts.Symbol, opts.Instance, ErrSymbolInUse)
		}
		return nil, fmt.Errorf("demo: create instrument: %w", err)
	}

	step("Allocating holder party %q…", opts.HolderAlias)
	holder, herr := ensureDemoParty(ctx, deps, opts, opts.HolderAlias)
	if herr != nil {
		return nil, fmt.Errorf("demo: allocate holder: %w", herr)
	}

	step("Minting %s %s to %s…", opts.InitialSupply, opts.Symbol, opts.HolderAlias)
	if err := demoMint(ctx, out, MintOptions{
		Instance:   opts.Instance,
		Instrument: opts.Symbol,
		To:         holder.PartyID,
		Amount:     opts.InitialSupply,
		Endpoint:   opts.Endpoint,
		Endpoints:  opts.endpoints,
		Role:       opts.Role,
		Insecure:   opts.Insecure,
	}); err != nil {
		return nil, fmt.Errorf("demo: mint supply: %w", err)
	}

	step("Demo token %s is live and transferable.", opts.Symbol)
	return &DemoResult{Token: created.TokenRef, Issuer: *issuer, Holder: holder, Seeded: true}, nil
}

func ensureDemoParty(ctx context.Context, deps Deps, opts DemoOptions, alias string) (*registry.PartyRef, error) {
	ref, err := demoPartyNew(ctx, deps, PartyOptions{
		Instance: opts.Instance,
		Alias:    alias,
		Endpoint: opts.Endpoint,
		Role:     opts.Role,
		Insecure: opts.Insecure,
	})
	if err == nil {
		return ref, nil
	}
	if errors.Is(err, ErrAliasInUse) {
		if state, rerr := registry.Read(opts.Instance); rerr == nil {
			if existing, ok := state.Parties[alias]; ok {
				return &existing, nil
			}
		}
	}
	return nil, err
}

func runDemoV1(ctx context.Context, out io.Writer, deps Deps, opts DemoOptions) (*DemoResult, error) {
	step := func(format string, a ...any) {
		if out != nil {
			_, _ = fmt.Fprintf(out, format+"\n", a...)
		}
	}
	source := roleOrDefault(opts.Instance, opts.Role)

	step("Allocating holder party %q…", opts.HolderAlias)
	holder, err := ensureDemoParty(ctx, deps, opts, opts.HolderAlias)
	if err != nil {
		return nil, fmt.Errorf("demo: allocate holder: %w", err)
	}

	step("Funding %s with %s Amulet from %s…", opts.HolderAlias, opts.SeedAmount, source)
	if ferr := demoFaucet(ctx, out, FaucetOptions{
		Instance:   opts.Instance,
		Instrument: amuletSymbol,
		To:         holder.PartyID,
		Amount:     opts.SeedAmount,
		Source:     source,
		Endpoint:   opts.Endpoint,
		Endpoints:  opts.endpoints,
		Role:       opts.Role,
		Insecure:   opts.Insecure,
	}); ferr != nil {
		return nil, fmt.Errorf("demo: fund holder with Amulet: %w", ferr)
	}

	step("Amulet demo is live and transferable — %s now holds %s Amulet.", opts.HolderAlias, opts.SeedAmount)
	return &DemoResult{
		Token:  registry.TokenRef{Name: amuletSymbol, Symbol: amuletSymbol, InstrumentID: amuletSymbol},
		Issuer: registry.PartyRef{Alias: source, Role: roleOrDefault(opts.Instance, opts.Role)},
		Holder: holder,
		Seeded: true,
	}, nil
}

const amuletSymbol = "Amulet"

func v2InstrumentCreateCapable(instance string) bool {
	st, err := registry.Read(instance)
	if err != nil {
		return false
	}
	return splice.SupportsTokenStandardV2(st.SpliceVersion)
}

func applyDemoV1Defaults(o DemoOptions) DemoOptions {
	if o.SeedAmount == "" {
		o.SeedAmount = "100"
	}
	if o.HolderAlias == "" {
		o.HolderAlias = "demo-holder"
	}
	return o
}

func applyDemoDefaults(o DemoOptions) DemoOptions {
	if o.Symbol == "" {
		o.Symbol = "DEMO"
	}
	if o.Name == "" {
		o.Name = "Demo Token"
	}
	if o.Decimals == 0 {
		o.Decimals = 6
	}
	if o.InitialSupply == "" {
		o.InitialSupply = "1000000"
	}
	if o.SeedAmount == "" {
		o.SeedAmount = "1000"
	}
	if o.IssuerAlias == "" {
		o.IssuerAlias = "demo-issuer"
	}
	if o.HolderAlias == "" {
		o.HolderAlias = "demo-holder"
	}
	return o
}
