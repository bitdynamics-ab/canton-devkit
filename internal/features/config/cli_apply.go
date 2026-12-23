package config

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
	"github.com/spf13/cobra"
)

func applyCommand(deps Deps) *cobra.Command {
	var (
		opts                     localnetconfig.ApplyOptions
		name, file, progressMode string
	)
	cmd := &cobra.Command{
		Use:   "apply [name]",
		Short: "Apply changes of a LocalNet config to a running instance",
		Long: `Apply a changed LocalNet config to a running instance that was created from
one: new parties, users, rights, wallets, amulets, packages and vetting. The
instance keeps running. Then apply verifies it against the file, as localnet
config verify --strict-balances does. Without --file, apply uses the saved copy
of the file again and creates what is missing.

A change that replaces the containers, such as a new validator or synchronizer,
is refused with the localnet up --apply-restart command that applies it. A
change that needs a new ledger, such as a removed validator or another
spliceVersion, is refused with the localnet up --recreate command, which
deletes the ledger data.

--phase runs one part of the provisioning again, for example funding after the
parties spent their amulets. It saves only the package IDs of what it uploads.
The phases are ` + provision.PhaseNames() + `;
vetting uploads the packages first.

Exit codes: 0 when the file is applied and verified, 1 when it is not valid or
is refused, 3 when the command is interrupted, 4 when provisioning fails, 5
when the instance does not match the file afterwards. The instance keeps
running after each of them.

The instance defaults to the name in the file, then to the only registered one.
The Web UI's API applies a file with POST /api/instances/{name}/config/apply.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			err := progress.ValidateProgressMode(progressMode)
			if err == nil && cmd.Flags().Changed("file") {
				opts.Input, err = localnetconfig.ReadInput(file)
			}
			if err == nil {
				if len(args) == 0 && name == "" && opts.Input != nil {
					name = localnetconfig.InstanceName(opts.Input.YAML)
				}
				name, err = instanceArg(cmd, args, name)
			}
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			prog := progress.NewProgress(progressMode, types.OperationApply, name, cmd.OutOrStdout(), cmd.ErrOrStderr())
			return exitcode.AsExitError(deps.ApplyConfig(cmd.Context(), prog, name, opts))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance name. Can also be passed as a positional argument.")
	cmd.Flags().StringVarP(&file, "file", "f", "", "Changed LocalNet config, or a built-in one: default or multi-sync. Defaults to the saved copy of the instance.")
	cmd.Flags().StringVar(&opts.Phase, "phase", "", "Run only this part of the provisioning: "+provision.PhaseNames()+".")
	progress.AddFlag(cmd, &progressMode)
	return cmd
}
