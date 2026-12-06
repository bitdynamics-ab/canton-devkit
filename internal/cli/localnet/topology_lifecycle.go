package localnet

import (
	"errors"
	"fmt"
	"os"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/spf13/cobra"
)

var (
	runTopologyApplyFn = localnet.RunTopologyApply
	exportTopologyFn   = localnet.ExportTopology
)

func buildTopologyApply() *cobra.Command {
	opts := &localnet.TopologyApplyOptions{}
	var file, progressMode string
	cmd := &cobra.Command{
		Use:   "apply [name] [-f file]",
		Short: "Apply topology changes that need no restart to a running instance",
		Long: `Apply a changed topology file to a running instance created from a topology:
new parties, users, rights, wallets, funding, packages and vetting. Then
the instance is verified against the file, as topology verify does, with
--strict-balances. Without -f, the instance's saved copy of the file is
applied again.

Changes that need the containers recreated, such as a new validator or
synchronizer, are refused with the command that applies them:
localnet up <name> -f <file> --apply-restart. Changes that need a new
instance, such as a removed validator or another spliceVersion, point to
--recreate, which deletes the ledger data.

--phase runs one provisioning phase of the applied topology again, for
example funding after the parties spent their amulets. The phases are
` + provision.PhaseNames() + `; vetting runs the packages phase first.

Exit codes: 0 applied and verified, 1 refused or invalid, 4 provisioning
failed, 5 applied but not verified. The Web UI applies a file with
POST /api/instances/{name}/topology/apply.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := instanceArg(cmd, args, &opts.Name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if file != "" {
				in, err := topologyInput(file)
				if err != nil {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
					return localnet.AsExitError(localnet.ExitUserError)
				}
				opts.Topology = in
				if opts.Name == "" {
					opts.Name = localnet.TopologyName(in.YAML)
				}
			}
			if opts.Name == "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "instance name required: `localnet topology apply <name>`, --name, or name in the topology file")
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if err := localnet.ValidateProgressMode(progressMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			prog := localnet.NewProgress(progressMode, types.OperationApply, opts.Name, cmd.OutOrStdout(), cmd.ErrOrStderr())
			return localnet.AsExitError(runTopologyApplyFn(cmd.Context(), prog, opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVarP(&file, "topology", "f", "", "Changed topology file, or a built-in profile. Defaults to the instance's saved copy.")
	cmd.Flags().StringVar(&opts.Phase, "phase", "", "Run only this provisioning phase of the applied topology: "+provision.PhaseNames()+".")
	addProgressFlag(cmd, &progressMode)
	return cmd
}

func buildTopologyExport() *cobra.Command {
	var name, out string
	cmd := &cobra.Command{
		Use:   "export [name]",
		Short: "Write the topology file of an existing instance",
		Long: `Write the topology file of an existing instance. For an instance created from a
topology, this is its saved copy of the file as last applied. For any other
instance, it is the built-in topology the instance runs, default or
multi-sync, with its name and spliceVersion: a starting point for moving it
to a topology file.

Without --out the file goes to stdout. The Web UI downloads the same file
from GET /api/instances/{name}/topology/export.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := instanceArg(cmd, args, &name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			resp, err := exportTopologyFn(name)
			switch {
			case errors.Is(err, registry.ErrNotFound):
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "instance %q not registered\n", name)
				return localnet.AsExitError(localnet.ExitUserError)
			case err != nil:
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitRuntimeFailure)
			}
			if out == "" {
				_, _ = fmt.Fprint(cmd.OutOrStdout(), resp.YAML)
				return nil
			}
			if err := os.WriteFile(out, []byte(resp.YAML), 0o644); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitRuntimeFailure)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Wrote the topology of %s to %s\n", resp.Instance, out)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVarP(&out, "out", "o", "", "File to write. Defaults to stdout.")
	return cmd
}
