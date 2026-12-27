package token

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

func findEndpoint(cmd *cobra.Command, deps Deps, instance, role, endpoint string) (resolvedLedger, error) {
	role, err := resolveRole(instance, role)
	if err != nil {
		return resolvedLedger{}, err
	}
	out := resolvedLedger{Endpoint: endpoint, Role: role, Endpoints: deps.endpoints(cmd.Context(), instance)}
	if out.Endpoint != "" {
		return out, nil
	}
	out.Endpoint, err = out.Endpoints.find(out.Role)
	return out, err
}

func endpointOrRecorded(cmd *cobra.Command, deps Deps, instance, role, endpoint string) (resolvedLedger, error) {
	found, err := findEndpoint(cmd, deps, instance, role, endpoint)
	if errors.Is(err, ErrLiveCheckFailed) {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v; showing what DevKit recorded, not the ledger\n", err)
		return found, nil
	}
	return found, err
}

type resolvedLedger struct {
	Endpoint  string
	Role      string
	Endpoints endpointLookup
}

func resolveEndpoint(cmd *cobra.Command, deps Deps, instance, role, endpoint string) (resolvedLedger, error) {
	found, err := findEndpoint(cmd, deps, instance, role, endpoint)
	if err != nil {
		return resolvedLedger{}, err
	}
	if found.Endpoint == "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
			"no captured ledger port for instance %q role %q — restart it so ports are recorded, or pass --endpoint host:port\n",
			instance, found.Role)
		return resolvedLedger{}, errSilent
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "using %s as %s\n", found.Endpoint, found.Role)
	return found, nil
}
