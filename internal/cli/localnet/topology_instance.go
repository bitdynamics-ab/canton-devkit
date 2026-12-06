package localnet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/spf13/cobra"
)

var runTopologyVerifyFn = localnet.RunTopologyVerify

func instanceArg(cmd *cobra.Command, args []string, name *string) error {
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		if cmd.Flags().Changed("name") {
			return errors.New("provide the instance name as an argument OR --name, not both")
		}
		*name = strings.TrimSpace(args[0])
	}
	if *name == "" {
		return nil
	}
	return localnet.ValidateName(*name)
}

func buildTopologyVerify() *cobra.Command {
	opts := localnet.TopologyVerifyOptions{Format: check.FormatTable}
	cmd := &cobra.Command{
		Use:   "verify [name]",
		Short: "Check a running instance against its topology file",
		Long: `Check a running instance against the topology it was created from: each
validator is ready and connected to its declared synchronizers, each party is
hosted on them, each user has its declared primary party and rights, each
wallet is onboarded and holds its declared amulets, and each package is
uploaded and vetted on exactly the declared synchronizers.

This runs the declared.* checks of localnet check. A party holding less than
its declared amulets and a package vetted on a synchronizer the topology does
not declare are warnings; --strict-balances and --strict-vetting make them
failures. The report is saved under the instance's topology directory and
shown by topology status.

Exit codes: 0 when every declared item is in place, 5 when one is not, 1 for
an unknown instance or one created without a topology file, 4 when the checks
cannot run. The Web UI runs the same checks with
POST /api/instances/{name}/topology/verify.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := instanceArg(cmd, args, &opts.Name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if err := localnet.ValidateFormat(opts.Format, check.Formats()...); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			return localnet.AsExitError(runTopologyVerifyFn(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Format, "format", check.FormatTable, "Output format: table or json.")
	cmd.Flags().BoolVar(&opts.StrictBalances, "strict-balances", false, "Fail when a party holds less than its declared amulets.")
	cmd.Flags().BoolVar(&opts.StrictVetting, "strict-vetting", false, "Fail when a package is vetted on a synchronizer the topology does not declare.")
	return cmd
}

var topologyStatusFn = localnet.TopologyStatus

func buildTopologyStatus() *cobra.Command {
	format, name := "table", ""
	cmd := &cobra.Command{
		Use:   "status [name]",
		Short: "Show an instance's topology and its last verify result",
		Long: `Show the topology an instance was created from, as up planned it: the
validators and their ports, the synchronizers, parties, users, packages and
vetting, and the result of the last topology verify. The Web UI reads the
same data from GET /api/instances/{name}/topology.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := instanceArg(cmd, args, &name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if err := localnet.ValidateFormat(format, "table", "json"); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			return localnet.AsExitError(runTopologyStatus(cmd.OutOrStdout(), cmd.ErrOrStderr(), name, format))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&format, "format", "table", "Output format: table or json.")
	return cmd
}

func runTopologyStatus(out, errw io.Writer, name, format string) int {
	st, err := topologyStatusFn(name)
	switch {
	case errors.Is(err, registry.ErrNotFound), errors.Is(err, localnet.ErrNoTopology):
		_, _ = fmt.Fprintln(errw, err)
		return localnet.ExitUserError
	case err != nil:
		_, _ = fmt.Fprintln(errw, err)
		return localnet.ExitRuntimeFailure
	}
	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return localnet.ExitSuccess
	}
	plan := st.Plan
	_, _ = fmt.Fprintf(out, "%s · Splice %s · %s\n", st.Instance, plan.SpliceVersion, st.Status)
	if st.Source != "" {
		_, _ = fmt.Fprintf(out, "Topology: %s\n", st.Source)
	}
	_, _ = fmt.Fprintln(out)
	printTable(out, []string{"validator", "origin", "slot", "ledger", "admin", "json", "synchronizers"}, nodeRows(plan.Nodes))
	printTable(out, []string{"synchronizer", "origin", "slot", "sequencer", "mediator", "members"}, syncRows(plan.Synchronizers))
	printTable(out, []string{"party", "validator", "amulets", "synchronizers"}, partyRows(plan.Parties))
	printTable(out, []string{"user", "validator", "primary party", "rights"}, userRows(plan.Users))
	printTable(out, []string{"package", "source", "path", "dars", "upload to"}, packageRows("", plan.Packages))
	printTable(out, []string{"package", "synchronizer", "vetted by"}, vetRows(plan.Vetting))
	printLastVerify(out, st)
	return localnet.ExitSuccess
}

func printLastVerify(out io.Writer, st types.TopologyStatusResponse) {
	r := st.LastVerify
	if r == nil {
		_, _ = fmt.Fprintf(out, "Not verified yet: canton-devkit localnet topology verify %s\n", st.Instance)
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
