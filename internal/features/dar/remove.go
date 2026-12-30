package dar

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"github.com/spf13/cobra"
)

func buildRemove() *cobra.Command {
	var (
		conn        connectFlags
		purge       bool
		synchronize bool
	)
	cmd := &cobra.Command{
		Use:   "remove <main-package-id>",
		Short: "Unvet (or fully remove) a DAR on a participant",
		Long: `Revoke the vetting of a DAR on the targeted participant.

By default this is a reversible "unvet". The bytes stay on the
participant, but the synchronizer stops accepting new uses of the
packages. Re-enable with a fresh upload (which auto-vets) or a manual
vet call. With --instance, this covers every synchronizer that the
validator is connected to.

Pass --purge to unvet the DAR and delete its bytes. This is unsafe if
any contracts still reference the packages, so DevKit defaults to the
reversible path.

Exit codes:
  0  Operation completed
  1  Invalid arguments
  4  RPC failed`,
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			client, err := conn.connect(cmd.Context())
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "dar remove: %s\n", err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			defer func() { _ = client.Close() }()

			if purge {
				_, err := client.Package.RemoveDar(cmd.Context(), &adminproto.RemoveDarRequest{MainPackageId: id})
				if err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "dar remove --purge: %s\n", err)
					return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "purged: %s\n", id)
				return nil
			}

			if err := darops.Unvet(cmd.Context(), client.Package, id, conn.synchronizers); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "dar remove (unvet): %s\n", err)
				return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "unvetted: %s (use --purge to delete the bytes)\n", id)
			_ = synchronize
			return nil
		},
	}
	conn.register(cmd)
	cmd.Flags().BoolVar(&purge, "purge", false,
		"Delete the DAR bytes too. Unsafe if any contracts still reference the packages.")
	cmd.Flags().BoolVar(&synchronize, "synchronize", false,
		"Reserved for future Canton versions.")
	return cmd
}
