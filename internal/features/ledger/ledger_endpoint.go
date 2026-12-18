package ledger

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type ledgerEndpoint struct {
	Endpoint string
	Token    string
	Role     string
	Instance string
}

func resolveLedgerEndpoint(instance, role string) (ledgerEndpoint, error) {
	name, err := resolveInstanceName(instance)
	if err != nil {
		return ledgerEndpoint{}, err
	}
	if role == "" {
		role = string(splice.RoleAppProvider)
	}

	state, err := registry.Read(name)
	if err == registry.ErrNotFound {
		return ledgerEndpoint{}, fmt.Errorf("instance %q not registered (run `localnet up` first)", name)
	}
	if err != nil {
		return ledgerEndpoint{}, fmt.Errorf("read instance state: %w", err)
	}

	portKey := "participant_ledger_" + role
	port, ok := state.Ports[portKey]
	if !ok || port == 0 {
		return ledgerEndpoint{}, fmt.Errorf(
			"instance %q has no recorded participant ledger port for role %q — "+
				"restart it (`localnet down %s` then `localnet up %s`) "+
				"so the new up flow captures Canton API ports, or pass --endpoint host:port",
			name, role, name, name)
	}

	token, err := resolveLedgerJWT(state, role)
	if err != nil {
		return ledgerEndpoint{}, err
	}

	return ledgerEndpoint{
		Endpoint: "localhost:" + strconv.Itoa(port),
		Token:    token,
		Role:     role,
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

func resolveLedgerJWT(state *registry.State, role string) (string, error) {
	if c, ok := state.Credentials[role]; ok && c.JWT != "" {
		return c.JWT, nil
	}

	inputs, err := splice.LoadCredentialInputs(state.ProjectDir)
	if err != nil {
		return "", redactLedgerJWTs(fmt.Errorf(
			"no captured credentials for role %q and could not load env files (%w); "+
				"run `localnet creds %s --role %s --format raw` to confirm token "+
				"issuance, or pass --token explicitly",
			role, err, state.Name, role))
	}
	for _, in := range inputs {
		if string(in.Role) == role {
			tok, signErr := splice.SignToken(in)
			if signErr != nil {
				return "", redactLedgerJWTs(fmt.Errorf("sign token for role %q: %w", role, signErr))
			}
			return tok, nil
		}
	}
	return "", redactLedgerJWTs(fmt.Errorf(
		"no captured credentials and no env entry for role %q on instance %q; "+
			"run `localnet creds %s --role %s --format raw` to confirm what's "+
			"available, or pass --token explicitly",
		role, state.Name, state.Name, role))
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
