package token

import (
	"fmt"

	"github.com/spf13/cobra"
)

var resolveLedgerEndpointFn = ResolveLedgerEndpoint

type resolvedLedger struct {
	Endpoint string
	Role     string
}

func bestEffortEndpoint(instance, role, endpoint string) (resolvedLedger, error) {
	role, err := resolveRole(instance, role)
	if err != nil {
		return resolvedLedger{}, err
	}
	if endpoint == "" {
		endpoint = resolveLedgerEndpointFn(instance, role)
	}
	return resolvedLedger{Endpoint: endpoint, Role: role}, nil
}

func resolveEndpoint(cmd *cobra.Command, instance, role, endpoint string) (resolvedLedger, error) {
	resolved, err := bestEffortEndpoint(instance, role, endpoint)
	if err != nil {
		return resolvedLedger{}, err
	}
	if resolved.Endpoint == "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
			"no captured ledger port for instance %q role %q — restart it so ports are recorded, or pass --endpoint host:port\n",
			instance, resolved.Role)
		return resolvedLedger{}, errSilent
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "using %s as %s\n", resolved.Endpoint, resolved.Role)
	return resolved, nil
}
