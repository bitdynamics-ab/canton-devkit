package token

import (
	"errors"
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participantflag"
	"github.com/spf13/cobra"
)

func buildMint() *cobra.Command {
	var opts MintOptions
	cmd := &cobra.Command{
		Use:   "mint",
		Short: "Mint additional supply of a V2 instrument to a party",
		Long: `Mint --amount of an instrument (resolved by --instrument as symbol or
raw id) into --to's account on the V2 LocalNet. Issuer-only; the
underlying Daml choice (BurnMintV1.Mint) refuses non-issuer submitters.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := resolveEndpoint(cmd, opts.Instance, opts.Role, opts.Endpoint)
			if err != nil {
				return err
			}
			opts.Endpoint = resolved.Endpoint
			opts.Role = resolved.Role
			err = RunMint(cmd.Context(), cmd.OutOrStdout(), opts)
			if errors.Is(err, ErrNeedsV2LocalNet) || errors.Is(err, ErrUnresolvedLedgerEndpoint) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err.Error())
				return errSilent
			}
			return err
		},
	}
	cmd.Flags().StringVar(&opts.Instance, "instance", "", "Instance name. Required.")
	cmd.Flags().StringVar(&opts.Instrument, "instrument", "", "Instrument symbol or raw id. Required.")
	cmd.Flags().StringVar(&opts.To, "to", "", "Recipient party id. Required.")
	cmd.Flags().StringVar(&opts.Amount, "amount", "", "Decimal amount to mint. Required.")
	cmd.Flags().StringVar(&opts.Endpoint, "endpoint", "", "Participant gRPC endpoint (host:port). Defaults to the instance's captured ledger port; set to override which participant the live mint dials.")
	participantflag.Var(cmd.Flags(), &opts.Role, "", "Participant whose JWT authenticates the mint (default: the instance's default participant).")
	cmd.Flags().BoolVar(&opts.Insecure, "insecure", true, "Use plaintext gRPC (LocalNet default).")
	_ = cmd.MarkFlagRequired("instance")
	_ = cmd.MarkFlagRequired("instrument")
	_ = cmd.MarkFlagRequired("to")
	_ = cmd.MarkFlagRequired("amount")
	return cmd
}
