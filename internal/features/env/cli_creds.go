package env

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participantflag"
	"github.com/spf13/cobra"
)

func CredsCommand() *cobra.Command {
	opts := &credsOptions{Format: "table"}
	cmd := &cobra.Command{
		Use:   "creds [name]",
		Short: "Print captured Splice JWTs for a LocalNet instance",
		Long: `JWTs are HS256-signed with the documented dev-only "unsafe" secret
and are valid for the lifetime of the instance. They are captured at
` + "`localnet up`" + ` time and persisted in state.json (mode 0600).

Formats:
  table (default) — human-readable summary including JWTs
  env             — export AUTH_<PARTICIPANT>_TOKEN=... lines for eval $(...)
  json            — array of credential objects (JWTs included)
  raw             — single JWT (requires --participant)`,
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
			if err := validateCredsOptions(opts); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			return exitcode.AsExitError(
				runCreds(cmd.OutOrStdout(), cmd.ErrOrStderr(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance name. Can also be passed as a positional argument.")
	participantflag.Var(cmd.Flags(), &opts.Role, "", "Restrict to one participant; omit for all.")
	cmd.Flags().StringVar(&opts.Format, "format", "table", "Output format: table, env, json, or raw.")
	return cmd
}
