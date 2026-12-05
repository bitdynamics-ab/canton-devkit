package localnet

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

type LedgerEndpoint struct {
	Endpoint string
	Token    string
	Role     string
	Instance string
}

func ResolveLedgerEndpoint(instance, participant string) (LedgerEndpoint, error) {
	name, err := resolveInstanceName(instance)
	if err != nil {
		return LedgerEndpoint{}, err
	}

	state, err := registry.Read(name)
	if err == registry.ErrNotFound {
		return LedgerEndpoint{}, fmt.Errorf("instance %q not registered (run `localnet up` first)", name)
	}
	if err != nil {
		return LedgerEndpoint{}, fmt.Errorf("read instance state: %w", err)
	}

	p, err := participants.Resolve(state, participant)
	if err != nil {
		return LedgerEndpoint{}, err
	}
	port := p.Ports[registry.PortLedger]
	if port == 0 {
		return LedgerEndpoint{}, fmt.Errorf(
			"instance %q has no recorded participant ledger port for participant %q — "+
				"restart it (`localnet down %s` then `localnet up %s`) "+
				"so the new up flow captures Canton API ports, or pass --endpoint host:port",
			name, p.Name, name, name)
	}

	token, err := resolveLedgerJWT(state, p)
	if err != nil {
		return LedgerEndpoint{}, err
	}

	return LedgerEndpoint{
		Endpoint: "localhost:" + strconv.Itoa(port),
		Token:    token,
		Role:     p.Name,
		Instance: name,
	}, nil
}

// resolveInstanceName returns the explicit instance when set,
// otherwise the single registered instance. It errors (rather than
// guessing) when the registry holds zero or several instances — the
// `--name` help text promises "default: the only registered
// instance", and silently picking one of several would read the
// wrong ledger.
func resolveInstanceName(instance string) (string, error) {
	if instance != "" {
		return instance, nil
	}
	idx, err := registry.ReadIndex()
	if err != nil {
		return "", fmt.Errorf("list instances: %w", err)
	}
	switch len(idx.Entries) {
	case 0:
		return "", fmt.Errorf("no LocalNet instances registered — run `localnet up <name>`")
	case 1:
		return idx.Entries[0].Name, nil
	default:
		names := make([]string, 0, len(idx.Entries))
		for _, e := range idx.Entries {
			names = append(names, e.Name)
		}
		return "", fmt.Errorf("multiple instances registered (%v) — pass --name to choose one", names)
	}
}

func resolveLedgerJWT(state *registry.State, p registry.Participant) (string, error) {
	tok, err := participants.Token(state, p)
	if err != nil {
		return "", redactLedgerJWTs(fmt.Errorf(
			"no captured credentials for participant %q and could not sign a token (%w); "+
				"run `localnet creds %s --participant %s --format raw` to confirm token "+
				"issuance, or pass --token explicitly",
			p.Name, err, state.Name, p.Name))
	}
	return tok, nil
}

// ledgerJWTPattern matches a compact JWS (three base64url segments,
// header conventionally starting `eyJ`). Mirrors the token package's
// jwtPattern so the resolver's error path can't leak a bearer token.
var ledgerJWTPattern = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

// redactLedgerJWTs replaces any JWT-shaped substring in err with a
// fixed marker. Defence-in-depth: SignToken / LoadCredentialInputs
// return the token only on success, but a future change could embed
// credential material in an error string headed for the user's
// terminal.
func redactLedgerJWTs(err error) error {
	if err == nil {
		return nil
	}
	masked := ledgerJWTPattern.ReplaceAllString(err.Error(), "[redacted-jwt]")
	if masked == err.Error() {
		return err
	}
	return errors.New(masked)
}
