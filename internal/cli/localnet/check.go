package localnet

import (
	"fmt"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/spf13/cobra"
)

var runCheckFn = localnet.RunCheck

func buildCheck() *cobra.Command {
	opts := localnet.CheckOptions{Format: check.FormatTable}
	cmd := &cobra.Command{
		Use:   "check [name]",
		Short: "Check that a running LocalNet instance works end to end",
		Long: `Check that a running LocalNet instance works end to end: Docker, the
instance record, its containers and published ports, each participant's
JSON Ledger API, authentication and synchronizer connections, each
validator app and each wallet UI.

Every check has a stable ID, such as containers.healthy or
participant.app-provider.synchronizers. --only and --skip take IDs or
prefixes (participant.app-provider, ui.*) and can be repeated or
comma-separated. A check whose prerequisite failed is skipped.

Exit codes: 0 when every check passes (warnings allowed unless --strict),
5 when a check fails, 3 when --wait ends with a check still failing,
1 for an unknown instance or check ID, 4 when the checks cannot run.

The instance defaults to the only registered one. The Web UI's Health
card reads the same report from GET /api/instances/{name}/check.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
				if cmd.Flags().Changed("name") {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "provide the instance name as an argument OR --name, not both")
					return localnet.AsExitError(localnet.ExitUserError)
				}
				opts.Name = args[0]
			}
			if opts.Name != "" {
				if err := localnet.ValidateName(opts.Name); err != nil {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
					return localnet.AsExitError(localnet.ExitUserError)
				}
			}
			if err := localnet.ValidateFormat(opts.Format, check.Formats()...); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if opts.Wait < 0 {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "--wait must not be negative")
				return localnet.AsExitError(localnet.ExitUserError)
			}
			return localnet.AsExitError(runCheckFn(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Format, "format", check.FormatTable, "Output format: table or json.")
	cmd.Flags().StringSliceVar(&opts.Only, "only", nil, "Run only these check IDs or prefixes.")
	cmd.Flags().StringSliceVar(&opts.Skip, "skip", nil, "Leave out these check IDs or prefixes.")
	cmd.Flags().DurationVar(&opts.Wait, "wait", 0, "Retry every 5s until every check passes or this much time has passed, for example 10m.")
	cmd.Flags().BoolVar(&opts.Strict, "strict", false, "Treat warnings as failures.")
	return cmd
}
