package token

import (
	"errors"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/validatorflag"
	"github.com/spf13/cobra"
)

func buildFaucet(deps Deps) *cobra.Command {
	var opts FaucetOptions
	cmd := &cobra.Command{
		Use:   "faucet <party> <amount>",
		Short: "Fund a party from a well-known source (auto-accepted)",
		Long: `Transfer <amount> of an instrument from a funded source party to
<party>, auto-accepting the resulting TransferInstruction so the target is
funded in one step. The source defaults to the instrument's largest current
holder, so pass --source only to fund from a specific holder.

Nobody holds Amulet on a new LocalNet. Tap some in a wallet first, for
example the app-provider wallet that 'localnet status' lists.

<party> and --source accept aliases. Requires --instrument; --endpoint is
optional (empty auto-resolves from the instance, like the Web UI).`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.To = args[0]
			opts.Amount = args[1]
			resolved, epErr := resolveEndpoint(cmd, deps, opts.Instance, opts.Role, opts.Endpoint)
			if epErr != nil {
				return epErr
			}
			opts.Endpoint = resolved.Endpoint
			opts.Role = resolved.Role
			opts.Endpoints = resolved.Endpoints
			err := RunFaucet(cmd.Context(), cmd.OutOrStdout(), opts)
			if errors.Is(err, ErrNeedsV2LocalNet) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err.Error())
				return errSilent
			}
			return err
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.Instrument, "instrument", "", "Instrument symbol or raw id. Required.")
	cmd.Flags().StringVar(&opts.Source, "source", "", "Funding party (alias or id). Empty defaults to the instrument's largest holder.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Empty auto-resolves from the instance.")
	cmd.Flags().StringVar(&opts.Token, "token", "", "Bearer JWT. Empty auto-issues a per-participant token.")
	validatorflag.Var(cmd.Flags(), &opts.Role, "", "Validator whose JWT authenticates the submit. Default: the instance's default validator.")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	cmd.Flags().StringVar(&opts.RegistryURL, "registry-url", "", "Token registry base URL. Empty auto-derives from the instance's SV UI port.")
	_ = cmd.MarkFlagRequired("instance")
	_ = cmd.MarkFlagRequired("instrument")
	return cmd
}
