package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/outputformat"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func instanceArg(cmd *cobra.Command, args []string, name string) (string, error) {
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		if cmd.Flags().Changed("name") {
			return "", errors.New("provide the instance name as an argument OR --name, not both")
		}
		name = strings.TrimSpace(args[0])
	}
	if name != "" {
		if err := instancename.ValidateName(name); err != nil {
			return "", err
		}
	}
	return instancename.ResolveDefault(name)
}

func failInstance(errw io.Writer, name string, err error) int {
	switch {
	case errors.Is(err, registry.ErrNotFound):
		_, _ = fmt.Fprintf(errw, "No instance named %q is registered.\n", name)
	case errors.Is(err, localnetconfig.ErrNotFromFile):
		_, _ = fmt.Fprintf(errw, "%s: %s; create one with `canton-devkit localnet up <name> --file <file>`\n", name, err)
	case errors.Is(err, localnetconfig.ErrNotApplied):
		_, _ = fmt.Fprintf(errw, "%s: %s; run `canton-devkit localnet up %s`\n", name, err, name)
	case errors.Is(err, localnetconfig.ErrNoImplicit):
		_, _ = fmt.Fprintf(errw, "%s: %s\n", name, err)
	case check.BadSelection(err):
		_, _ = fmt.Fprintf(errw, "%s: its LocalNet config declares nothing to verify\n", name)
	default:
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitRuntimeFailure
	}
	return exitcode.ExitUserError
}

type verifyOptions struct {
	check.Request
	Format    string
	JUnitFile string
}

func verifyCommand(deps Deps) *cobra.Command {
	var (
		opts verifyOptions
		name string
	)
	cmd := &cobra.Command{
		Use:   "verify [name]",
		Short: "Check a running instance against the LocalNet config it was created from",
		Long: `Check a running instance against the LocalNet config it was created from:
each validator is ready and connected to its declared synchronizers, each
party is hosted on them, each user has its declared rights, each wallet is
onboarded, each party holds its declared amulets, and each package is
uploaded and vetted where the file declares it.

These are the declared.* checks of localnet check. A party that holds less
than its declared amulets and a package vetted on a synchronizer the file
does not declare are warnings; --strict-balances and --strict-vetting make
them failures. A failed check names the commands that repair it. localnet
config status shows the result of the last run.

--format junit prints JUnit XML. --format github prints the table with a
GitHub Actions annotation for each failure and warning, and appends a summary
to $GITHUB_STEP_SUMMARY when it is set. --junit-file also writes JUnit XML to
a file, whatever the format.

Exit codes: 0 when every declared item is in place (warnings allowed), 5 when
a check fails, 3 when the command is interrupted, 1 for an unknown instance or
one that was not created from a LocalNet config, 4 when the checks cannot run.

The instance defaults to the only registered one. The Web UI's API runs the
same checks with POST /api/instances/{name}/config/verify.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			err := outputformat.ValidateFormat(opts.Format, check.Formats()...)
			if err == nil {
				name, err = instanceArg(cmd, args, name)
			}
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return exitcode.AsExitError(runVerify(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), deps, name, opts))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Format, "format", check.FormatTable, "Output format: table, json, junit or github.")
	cmd.Flags().StringVar(&opts.JUnitFile, "junit-file", "", "Also write the report as JUnit XML to this file.")
	cmd.Flags().BoolVar(&opts.StrictBalances, "strict-balances", false, "Fail when a party holds less than its declared amulets.")
	cmd.Flags().BoolVar(&opts.StrictVetting, "strict-vetting", false, "Fail when a package is vetted on a synchronizer the file does not declare.")
	return cmd
}

func runVerify(ctx context.Context, out, errw io.Writer, deps Deps, name string, opts verifyOptions) int {
	report, err := deps.VerifyConfig(ctx, name, opts.Request)
	switch {
	case ctx.Err() != nil:
		_, _ = fmt.Fprintln(errw, ctx.Err())
		return exitcode.ExitTimeout
	case err != nil && report.SchemaVersion == 0:
		return failInstance(errw, name, err)
	case err != nil:
		_, _ = fmt.Fprintf(errw, "Warning: %s\n", err)
	}
	if err := check.WriteReport(out, opts.Format, opts.JUnitFile, report, check.Output{Title: verifyTitle}); err != nil {
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitRuntimeFailure
	}
	check.RecordFailures(report)
	if check.Failed(report, false) {
		return exitcode.ExitCheckFailed
	}
	return exitcode.ExitSuccess
}

func statusCommand() *cobra.Command {
	var name, format string
	cmd := &cobra.Command{
		Use:   "status [name]",
		Short: "Show the LocalNet config an instance runs and the last verify",
		Long: `Show the plan of the LocalNet config an instance was created from, as the
last localnet up or config apply that finished applied it: the validators,
their planned ports, the synchronizers, parties, users, packages and vetting.
The output ends with the result of the last verify, whether localnet config
verify, config apply, localnet up or localnet start --verify ran it.

It reads the files DevKit saved for the instance and does not contact the
instance; localnet config verify checks the instance itself.

Exits 0 when it shows the instance, 1 for an unknown instance or one that was
not created from a LocalNet config, and 4 when a saved file cannot be read.

The instance defaults to the only registered one. The Web UI's API returns the
same data from GET /api/instances/{name}/config.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			err := outputformat.ValidateFormat(format, "table", "json")
			if err == nil {
				name, err = instanceArg(cmd, args, name)
			}
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			return exitcode.AsExitError(runStatus(cmd.OutOrStdout(), cmd.ErrOrStderr(), name, format))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&format, "format", "table", "Output format: table or json.")
	return cmd
}

func runStatus(out, errw io.Writer, name, format string) int {
	st, err := statusOf(name)
	if err != nil {
		return failInstance(errw, name, err)
	}
	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return exitcode.ExitSuccess
	}
	_, _ = fmt.Fprintf(out, "%s · Splice %s · %s\n", st.Instance, st.Plan.SpliceVersion, st.Status)
	if st.Source != "" {
		_, _ = fmt.Fprintf(out, "LocalNet config: %s\n", st.Source)
	}
	_, _ = fmt.Fprintln(out)
	printDeclared(out, "", st.Plan)
	printLastVerify(out, st)
	return exitcode.ExitSuccess
}

func printLastVerify(out io.Writer, st types.LocalNetConfigStatusResponse) {
	r := st.LastVerify
	if r == nil {
		_, _ = fmt.Fprintf(out, "Not verified yet: canton-devkit localnet config verify %s\n", st.Instance)
		return
	}
	s := r.Summary
	_, _ = fmt.Fprintf(out, "Last verify %s: %s · %d passed, %d failed, %d warned, %d skipped\n", r.StartedAt, r.Overall, s.Passed, s.Failed, s.Warned, s.Skipped)
	for _, res := range r.Results {
		if res.Status == types.CheckFail || res.Status == types.CheckWarn {
			_, _ = fmt.Fprintf(out, "  %s %s  %s\n", res.Status, res.ID, res.Message)
		}
	}
}

func exportCommand() *cobra.Command {
	var (
		name, file string
		force      bool
	)
	cmd := &cobra.Command{
		Use:   "export [name]",
		Short: "Write the LocalNet config of an instance",
		Long: `Write the LocalNet config of an instance. For an instance created from a file,
this is its saved copy of the file; relative dar and project paths in it start
from the folder of the original file. For any other instance, it is the
built-in config the instance runs, default or multi-sync, with its name and
spliceVersion, and localnet up --file accepts it for that instance. An
instance on a Splice version that LocalNet config files do not support has no
such file, and the command says so.

Without --out, or with --out -, the file goes to standard output. An existing
file is kept unless --force is set. Exits 1 for an unknown instance, for one
without such a file and for a file that is kept, and 4 when the saved copy
cannot be read or --out cannot be written.

The instance defaults to the only registered one. The Web UI's API returns the
same file from GET /api/instances/{name}/config/export.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := instanceArg(cmd, args, name)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			return exitcode.AsExitError(runExport(cmd.OutOrStdout(), cmd.ErrOrStderr(), name, file, force))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVarP(&file, "out", "o", "", "File to write, or - for standard output, the default.")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite the file if it exists.")
	return cmd
}

func runExport(out, errw io.Writer, name, file string, force bool) int {
	resp, err := exportOf(name)
	if err != nil {
		return failInstance(errw, name, err)
	}
	if file == "" || file == "-" {
		_, _ = fmt.Fprint(out, resp.YAML)
		return exitcode.ExitSuccess
	}
	err = writeNewFile(file, []byte(resp.YAML), force)
	switch {
	case errors.Is(err, fs.ErrExist):
		_, _ = fmt.Fprintf(errw, "%s already exists; pass --force to overwrite it\n", file)
		return exitcode.ExitUserError
	case err != nil:
		_, _ = fmt.Fprintln(errw, err)
		return exitcode.ExitRuntimeFailure
	}
	_, _ = fmt.Fprintf(out, "Wrote the LocalNet config of %s to %s\n", name, file)
	return exitcode.ExitSuccess
}
