package participants

import (
	"fmt"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/spf13/cobra"
)

func Command() *cobra.Command {
	opts := options{Format: "table"}
	cmd := &cobra.Command{
		Use:   "participants [name]",
		Short: "List the participants of a LocalNet instance",
		Long: `List the participants of a LocalNet instance: name, kind, the default
participant, the host ports of the Ledger, Admin and JSON APIs, and the
wallet UI port. Any --participant flag accepts these names.

The instance defaults to the only registered one. The Web UI reads the
same data from GET /api/instances/{name}/participants.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
				if cmd.Flags().Changed("name") {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "provide the instance name as an argument OR --name, not both")
					return exitcode.AsExitError(exitcode.ExitUserError)
				}
				opts.Name = args[0]
			}
			if opts.Name != "" {
				if err := instancename.ValidateName(opts.Name); err != nil {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
					return exitcode.AsExitError(exitcode.ExitUserError)
				}
			}
			if err := outputformat.ValidateFormat(opts.Format, "table", "json"); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			return exitcode.AsExitError(run(cmd.OutOrStdout(), cmd.ErrOrStderr(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Format, "format", "table", "Output format: table or json.")
	return cmd
}
