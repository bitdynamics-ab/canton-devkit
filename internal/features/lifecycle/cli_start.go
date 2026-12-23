package lifecycle

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/spf13/cobra"
)

func StartCommand() *cobra.Command {
	opts := &StartOptions{}
	cmd := &cobra.Command{
		Use:   "start [name]",
		Short: "Start a LocalNet instance, creating it if it doesn't exist yet",
		Long: `Bring a LocalNet instance to a running state based on its
current status:

  - stopped with runtime state present: start existing services
  - stopped with runtime state removed: recreate services
  - created from a LocalNet config, and the last up with it did not finish:
    run up again with the saved config
  - not registered yet: create and start the LocalNet
  - already running: no action
  - paused: use 'localnet resume' instead

--verify then checks an instance created from a LocalNet config against its
file, as 'localnet config verify' does, or as 'localnet up' does when start has
to run up again. An instance that is already running is checked too.

Use 'localnet up' directly when you need to choose a version or profiles.`,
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
			prog := progress.NewTextProgress(cmd.OutOrStdout(), cmd.ErrOrStderr())
			return exitcode.AsExitError(
				RunStart(cmd.Context(), prog, cmd.OutOrStdout(), cmd.ErrOrStderr(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Name of the instance to start. Can also be passed as a positional argument.")
	cmd.Flags().BoolVar(&opts.SkipWait, "no-wait", false, "Skip the post-start readiness wait when starting existing services.")
	cmd.Flags().BoolVar(&opts.Verify, "verify", false, "Verify the instance against its LocalNet config once it is running. Exits 5 when a declared check fails.")
	return cmd
}
