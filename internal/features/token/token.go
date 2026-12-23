package token

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var ErrSymbolInUse = errors.New("symbol already in use on this instance")

type CreateOptions struct {
	Instance string

	Name          string
	Symbol        string
	Decimals      int
	InitialSupply string
	Issuer        string

	Submit bool

	Endpoint string
	Role     string
	Insecure bool
}

type CreateResult struct {
	TokenRef    registry.TokenRef
	VettedRoles []string
}

func (r *CreateResult) Response() types.TokenCreateResponse {
	return types.TokenCreateResponse{
		SchemaVersion: types.SchemaVersion,
		TokenRef:      types.TokenRef(r.TokenRef),
		VettedRoles:   r.VettedRoles,
	}
}

func firstLocalPartyForRole(opts CreateOptions, role string) (string, error) {
	role = roleOrDefault(opts.Instance, role)
	ctx := context.Background()
	client, cleanup, err := dialLedgerFn(ctx, LedgerConn{
		Endpoint: opts.Endpoint,
		Insecure: opts.Insecure,
		Instance: opts.Instance,
		Role:     role,
	})
	if err != nil {
		return "", fmt.Errorf("resolve issuer party for role %q: %w", role, err)
	}
	defer cleanup()
	parties, err := localPartiesForRole(ctx, client, role)
	if err != nil {
		return "", fmt.Errorf("list issuer parties for role %q: %w", role, err)
	}
	if len(parties) == 0 {
		return "", fmt.Errorf("no local issuer party found for role %q", role)
	}
	sort.Strings(parties)
	return parties[0], nil
}

func resolveCreateIssuer(opts CreateOptions) (string, error) {
	issuer := ResolveAlias(aliasMapForInstance(opts.Instance), opts.Issuer)
	if opts.Endpoint == "" || strings.Contains(issuer, "::") {
		return issuer, nil
	}
	role := roleOrDefault(opts.Instance, opts.Role)
	identities := Identities(opts.Instance)
	switch {
	case issuer == "":
		return firstLocalPartyForRole(opts, role)
	case slices.Contains(identities, issuer):
		if issuer != role {
			return "", fmt.Errorf("issuer %q must match --participant %q; rerun with --participant %s",
				issuer, role, issuer)
		}
		return firstLocalPartyForRole(opts, role)
	default:
		return "", fmt.Errorf(
			"unknown issuer %q: pass a party id, a role name (%s), or a registered alias",
			issuer, strings.Join(identities, ", "))
	}
}

func RunCreate(out io.Writer, deps Deps, opts CreateOptions) (*CreateResult, error) {
	if opts.Endpoint != "" {
		opts.Role = roleOrDefault(opts.Instance, opts.Role)
	}
	issuer, err := resolveCreateIssuer(opts)
	if err != nil {
		return nil, err
	}
	opts.Issuer = issuer

	if err := validateCreate(opts); err != nil {
		return nil, err
	}

	var vettedRoles []string
	ref, err := deps.PutToken(opts.Instance, func(state *registry.State) (registry.TokenRef, error) {
		if _, dup := state.Tokens[opts.Symbol]; dup {
			return registry.TokenRef{}, fmt.Errorf("%w: %q", ErrSymbolInUse, opts.Symbol)
		}
		instrumentID := opts.Symbol
		status := "on-ledger"
		if opts.Endpoint == "" {
			var err error
			if instrumentID, err = newInstrumentID(); err != nil {
				return registry.TokenRef{}, fmt.Errorf("generate instrument id: %w", err)
			}
			status = "recorded"
		} else {
			var err error
			vettedRoles, err = ensureTokenRules(out, opts)
			if err != nil {
				return registry.TokenRef{}, err
			}
		}
		return registry.TokenRef{
			Name:          opts.Name,
			Symbol:        opts.Symbol,
			Decimals:      opts.Decimals,
			InitialSupply: opts.InitialSupply,
			IssuerParty:   opts.Issuer,
			InstrumentID:  instrumentID,
			CreatedAt:     time.Now().UTC().Format(time.RFC3339),
			Status:        status,
		}, nil
	})
	if err != nil {
		return nil, err
	}

	if out != nil {
		_, _ = fmt.Fprintf(out,
			"Recorded V2 instrument %q (symbol=%s, instrument_id=%s, issuer=%s).\n"+
				"Initial supply %s with %d decimals.\n",
			ref.Name, ref.Symbol, ref.InstrumentID, ref.IssuerParty,
			ref.InitialSupply, ref.Decimals)
		if opts.Endpoint != "" {
			_, _ = fmt.Fprintln(out,
				"Created on-ledger: a TokenRules contract anchors this instrument "+
					"for the issuer. `token mint --endpoint ...` can now mint supply.")
			if len(vettedRoles) > 0 {
				_, _ = fmt.Fprintf(out, "Vetted test-token DARs on %s.\n", strings.Join(vettedRoles, ", "))
			}
		} else {
			_, _ = fmt.Fprintln(out,
				"Note: instrument is recorded LOCALLY only — pass --endpoint to "+
					"create it on-ledger (requires the splice-test-token-v2 DAR "+
					"uploaded). Subsequent commands can resolve --instrument by symbol.")
		}
	}
	return &CreateResult{TokenRef: ref, VettedRoles: vettedRoles}, nil
}

func ListTokens(instance string) ([]registry.TokenRef, error) {
	state, err := registry.Read(instance)
	if err != nil {
		return nil, fmt.Errorf("read instance state: %w", err)
	}
	out := make([]registry.TokenRef, 0, len(state.Tokens))
	for _, t := range state.Tokens {
		out = append(out, t)
	}
	return out, nil
}

func ResolveBySymbol(instance, symbol string) (registry.TokenRef, error) {
	state, err := registry.Read(instance)
	if err != nil {
		return registry.TokenRef{}, err
	}
	if t, ok := state.Tokens[symbol]; ok {
		return t, nil
	}
	return registry.TokenRef{},
		fmt.Errorf("no instrument with symbol %q on instance %q "+
			"(use `localnet token create` first, or pass --instrument by full id)",
			symbol, instance)
}

func validateCreate(opts CreateOptions) error {
	if opts.Instance == "" {
		return errors.New("instance name is required")
	}
	if opts.Name == "" {
		return errors.New("instrument name is required")
	}
	sym := opts.Symbol
	if sym == "" {
		return errors.New("symbol is required")
	}
	if len(sym) > 16 {
		return fmt.Errorf("symbol %q exceeds 16 characters", sym)
	}
	for i := 0; i < len(sym); i++ {
		c := sym[i]
		switch {
		case c >= 'A' && c <= 'Z':
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9':
		case c == '_':
		default:
			return fmt.Errorf("symbol %q contains disallowed character %q "+
				"(allowed: letters, digits, underscore)", sym, c)
		}
	}
	if opts.Decimals < 0 || opts.Decimals > 18 {
		return fmt.Errorf("decimals %d out of range [0..18]", opts.Decimals)
	}
	if opts.InitialSupply == "" {
		return errors.New("initial supply is required (decimal string)")
	}
	if !looksLikeDecimal(opts.InitialSupply) {
		return fmt.Errorf("initial supply %q is not a valid decimal number",
			opts.InitialSupply)
	}
	if isZeroDecimal(opts.InitialSupply) {
		return fmt.Errorf("initial supply %q must be greater than zero",
			opts.InitialSupply)
	}
	intDigits, fracDigits := countDecimalDigits(opts.InitialSupply)
	if intDigits+fracDigits > damlNumericMaxDigits {
		return fmt.Errorf(
			"initial supply %q has %d significant digits, exceeding the %d-digit Numeric limit",
			opts.InitialSupply, intDigits+fracDigits, damlNumericMaxDigits)
	}
	if fracDigits > opts.Decimals {
		return fmt.Errorf(
			"initial supply %q has %d fractional digits, exceeding the declared decimals=%d",
			opts.InitialSupply, fracDigits, opts.Decimals)
	}
	if opts.Issuer == "" {
		return errors.New("issuer party is required")
	}
	if err := validatePartyID("issuer", opts.Issuer); err != nil {
		return err
	}
	return nil
}

var partyIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_#./-]*$`)

func validatePartyID(field, v string) error {
	if !partyIDPattern.MatchString(v) {
		return fmt.Errorf(
			"%s %q is not a valid party id (expected alphanumeric, optionally `hint::fingerprint`)",
			field, v)
	}
	return nil
}

func looksLikeDecimal(s string) bool {
	if s == "" {
		return false
	}
	sawDot := false
	sawDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			sawDigit = true
		case c == '.':
			if sawDot {
				return false
			}
			sawDot = true
		default:
			return false
		}
	}
	return sawDigit
}

const damlNumericMaxDigits = 38

func countDecimalDigits(s string) (intDigits, fracDigits int) {
	intPart, fracPart := splitDecimal(s)
	return len(intPart), len(fracPart)
}

func newInstrumentID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return strings.ToLower(hex.EncodeToString(b[:])), nil
}
