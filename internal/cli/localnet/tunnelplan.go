package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/spf13/cobra"
)

func buildTunnelPlan() *cobra.Command {
	opts := localnet.TunnelPlanOptions{Format: "ssh"}
	cmd := &cobra.Command{
		Use:   "tunnel-plan [name]",
		Short: "Print the SSH port forwards that reach an instance on another machine",
		Long: `Print the ssh command that forwards every published port of an instance
from the machine it runs on to 127.0.0.1 on yours. Run it where the
instance runs, then run the printed command on your machine.

Each local port is the same number as on the instance's machine. The
wallet and Splice UI gateways (app_user_ui, app_provider_ui, sv_ui) must
keep their numbers, because the wallet redirects carry them; the other
forwards could move to another local port if one is busy. ssh exits when
a port cannot be forwarded (ExitOnForwardFailure).

The SSH login comes from --ssh, or from the remote block of the
instance's topology file; otherwise the command ends in <user>@<host>.
--format json prints the forwards with their class and whether they are
required. The Web UI copies the same command from
GET /api/instances/{name}/tunnel-plan.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := instanceArg(cmd, args, &opts.Name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if err := localnet.ValidateFormat(opts.Format, "ssh", "json"); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			return localnet.AsExitError(localnet.RunTunnelPlan(cmd.OutOrStdout(), cmd.ErrOrStderr(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Format, "format", "ssh", "Output format: ssh or json.")
	cmd.Flags().StringVar(&opts.Target.Destination, "ssh", "", "SSH login of the machine the instance runs on: [user@]host.")
	cmd.Flags().IntVar(&opts.Target.Port, "ssh-port", 0, "SSH port of that machine, when it is not 22.")
	cmd.Flags().StringVar(&opts.Target.IdentityFile, "identity-file", "", "Private key the ssh command should use.")
	return cmd
}
