package token

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/token"
	"github.com/spf13/cobra"
)

var resolveLedgerEndpointFn = token.ResolveLedgerEndpoint

func bestEffortEndpoint(instance, role, endpoint string) string {
	if endpoint != "" {
		return endpoint
	}
	if role == "" {
		role = token.DefaultRole
	}
	return resolveLedgerEndpointFn(instance, role)
}

type resolvedLedger struct {
	Endpoint string
	Role     string
}

func resolveEndpoint(cmd *cobra.Command, instance, role, endpoint string) (resolvedLedger, error) {
	if role == "" {
		role = token.DefaultRole
	}
	ep := bestEffortEndpoint(instance, role, endpoint)
	if ep == "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
			"no captured ledger port for instance %q role %q — restart it so ports are recorded, or pass --endpoint host:port\n",
			instance, role)
		return resolvedLedger{}, errSilent
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "using %s as %s\n", ep, role)
	return resolvedLedger{Endpoint: ep, Role: role}, nil
}
