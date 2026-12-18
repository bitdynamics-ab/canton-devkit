package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/spf13/cobra"
)

func StatusCommand() *cobra.Command {
	opts := &localnet.StatusOptions{}
	cmd := &cobra.Command{
		Use:   "status [name]",
		Short: "Show LocalNet services, endpoints, identities",
		Long: `Show saved LocalNet details and current service status when
Docker is available. Saved details are still shown if Docker is unreachable.

Use --format=json for script-friendly output. --no-live skips live service
checks and prints saved instance details only.

JWTs in credentials contain the captured LocalNet values. LocalNet uses
dev-only credentials and is intended for loopback development.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := instancename.ResolveName(cmd, args)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			opts.Name = name
			if err := instancename.ValidateName(opts.Name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := outputformat.ValidateFormat(opts.Format, "table", "json"); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			return exitcode.AsExitError(
				localnet.RunStatus(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance to inspect. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Format, "format", "table", "Output format: table or json.")
	cmd.Flags().BoolVar(&opts.NoLive, "no-live", false, "Skip live service checks; print saved instance details only.")
	return cmd
}
