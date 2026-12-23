package check

import (
	"fmt"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/spf13/cobra"
)

func Command(deps Deps) *cobra.Command {
	var opts options
	cmd := &cobra.Command{
		Use:   "check [name]",
		Short: "Check that a running LocalNet instance works end to end",
		Long: `Check that a running LocalNet instance works end to end: Docker, the
instance record, its containers and published ports, each participant's JSON
Ledger API, authentication and synchronizer connections, and each wallet UI.

An instance created from a LocalNet config also has the saved copy of its
config, each validator app and what the file declares checked. The
declared.* checks are the ones localnet config verify runs.

Every check has a stable ID, such as containers.healthy or
participant.app-provider.synchronizers. --only and --skip take IDs or
prefixes (participant.app-provider, ui.*) and can be repeated or
comma-separated. A check whose prerequisite failed is skipped. A failed
check names the commands that repair it.

Exit codes: 0 when every check passes (warnings allowed unless --strict),
5 when a check fails, 3 when --wait ends with a check still failing or the
command is interrupted, 1 for an unknown instance or check ID and when --only
and --skip leave no check to run, 4 when the checks cannot run.

--format junit prints JUnit XML. --format github prints the table with a
GitHub Actions annotation for each failure and warning, and appends a summary
to $GITHUB_STEP_SUMMARY when it is set. --junit-file also writes JUnit XML to
a file, whatever the format.

The instance defaults to the only registered one. The Web UI's Health
card reads the same report from GET /api/instances/{name}/check.`,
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
			opts.Only, opts.Skip = check.Selectors(opts.Only), check.Selectors(opts.Skip)
			if err := validate(opts); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return exitcode.AsExitError(run(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), deps, opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Format, "format", check.FormatTable, "Output format: table, json, junit or github.")
	cmd.Flags().StringVar(&opts.JUnitFile, "junit-file", "", "Also write the report as JUnit XML to this file.")
	cmd.Flags().StringSliceVar(&opts.Only, "only", nil, "Run only these check IDs or prefixes.")
	cmd.Flags().StringSliceVar(&opts.Skip, "skip", nil, "Leave out these check IDs or prefixes.")
	cmd.Flags().DurationVar(&opts.Wait, "wait", 0, "Retry every 5s until every check passes or this much time has passed, for example 10m. A run that has started is always finished.")
	cmd.Flags().BoolVar(&opts.Strict, "strict", false, "Treat warnings as failures.")
	return cmd
}

func validate(opts options) error {
	if opts.Name != "" {
		if err := instancename.ValidateName(opts.Name); err != nil {
			return err
		}
	}
	if err := outputformat.ValidateFormat(opts.Format, check.Formats()...); err != nil {
		return err
	}
	if opts.Wait < 0 {
		return fmt.Errorf("--wait must not be negative")
	}
	return nil
}
