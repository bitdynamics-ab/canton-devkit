package ledger

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type ledgerEndpoint struct {
	Endpoint string
	Token    string
	Role     string
	Instance string
}

func resolveLedgerEndpoint(instance, participant string) (ledgerEndpoint, error) {
	name, err := resolveInstanceName(instance)
	if err != nil {
		return ledgerEndpoint{}, err
	}

	state, err := registry.Read(name)
	if err == registry.ErrNotFound {
		return ledgerEndpoint{}, fmt.Errorf("instance %q not registered (run `localnet up` first)", name)
	}
	if err != nil {
		return ledgerEndpoint{}, fmt.Errorf("read instance state: %w", err)
	}

	p, err := participants.Resolve(state, participant)
	if err != nil {
		return ledgerEndpoint{}, err
	}
	port := p.Ports[registry.PortLedger]
	if port == 0 {
		return ledgerEndpoint{}, fmt.Errorf(
			"instance %q has no recorded participant ledger port for participant %q — "+
				"restart it (`localnet down %s` then `localnet up %s`) "+
				"so the new up flow captures Canton API ports, or pass --endpoint host:port",
			name, p.Name, name, name)
	}

	token, err := resolveLedgerJWT(state, p)
	if err != nil {
		return ledgerEndpoint{}, err
	}

	return ledgerEndpoint{
		Endpoint: "localhost:" + strconv.Itoa(port),
		Token:    token,
		Role:     p.Name,
		Instance: name,
	}, nil
}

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
				"run `localnet creds %s --role %s --format raw` to confirm token "+
				"issuance, or pass --token explicitly",
			p.Name, err, state.Name, p.Name))
	}
	return tok, nil
}

var ledgerJWTPattern = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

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
