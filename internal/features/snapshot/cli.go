package snapshot

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	"github.com/spf13/cobra"
)

func Command() *cobra.Command {
	var name, to, progressMode string
	cmd := &cobra.Command{
		Use:   "snapshot [name]",
		Short: "Capture a LocalNet's database + registry state to a tarball",
		Long: `Captures a logical PostgreSQL dump (pg_dumpall) of the named
LocalNet's database, plus the instance's registry.State, into a single
.tgz archive. A LocalNet keeps all of its state — ledger, contracts,
parties, node identities/keys — in that one Postgres, so the dump is the
whole instance. This is the same backup method Canton and Splice
document for their nodes, and the header (snapshot.json) is written
FIRST so 'restore' can stream-validate schema + Splice version before
loading anything. The snapshot of an instance created from a LocalNet
config also holds the file and the plan that 'up' applied.

The instance MUST be running — pg_dumpall reads from a live Postgres.

For a consistent capture, the node containers are paused (docker pause)
for the duration of the dump and resumed afterwards, so no component
writes to the database while the backup runs — Canton's documented rule
for a single-step whole-cluster backup. With every database frozen at
one instant, the cross-database ordering invariant holds automatically,
so the snapshot is application-consistent, not merely crash-consistent.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := instancename.ResolveName(cmd, args)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			name = resolved
			if err := instancename.ValidateName(name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if to == "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "--to is required")
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := progress.ValidateProgressMode(progressMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			prog := progress.NewProgress(progressMode, types.OperationSnapshot, name,
				cmd.OutOrStdout(), cmd.ErrOrStderr())
			return exitcode.AsExitError(
				runSnapshotWithProgress(cmd.Context(), prog, name, to))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance to snapshot. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&to, "to", "", "Required. Destination archive path (.tgz).")
	_ = cmd.MarkFlagRequired("to")
	progress.AddFlag(cmd, &progressMode)
	return cmd
}

func RestoreCommand(deps Deps) *cobra.Command {
	var name, from, progressMode string
	var force bool
	cmd := &cobra.Command{
		Use:   "restore [name]",
		Short: "Restore a LocalNet's database + registry state from a snapshot tarball",
		Long: `Loads the database dump from the named snapshot archive back
into the instance's Postgres AND re-registers the instance via the
state.json embedded in the archive. The instance also gets the LocalNet
config the snapshot holds; a snapshot without one takes the config of
the instance away. The archive is validated before anything is touched.
The load runs against a throwaway Postgres on the instance's data volume
— no nodes, so no open connections block it.

If the snapshot's Splice version or topology fingerprint differs from
the instance's, restore refuses unless --force is set.

A restore deletes every database of the instance, also the ones that are
not in the snapshot. Take a snapshot of the instance first if you still
need its ledger.

The instance must already exist: its database volume is created by
'localnet up X', so run that once first. It must NOT be running — run
'localnet down X' first. The restore leaves it stopped; run
'localnet up X' to start it on the restored database.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := instancename.ResolveName(cmd, args)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			name = resolved
			if err := instancename.ValidateName(name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if from == "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "--from is required")
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := progress.ValidateProgressMode(progressMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			prog := progress.NewProgress(progressMode, types.OperationRestore, name,
				cmd.OutOrStdout(), cmd.ErrOrStderr())
			return exitcode.AsExitError(
				runRestoreWithProgress(cmd.Context(), prog, deps, name, snapshotfile.Source{Path: from}, force))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Instance to restore into. Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&from, "from", "", "Required. Source archive path (.tgz).")
	cmd.Flags().BoolVar(&force, "force", false,
		"Override the Splice-version and topology-fingerprint mismatch refusals. Databases of the instance that the snapshot does not have are deleted for good.")
	_ = cmd.MarkFlagRequired("from")
	progress.AddFlag(cmd, &progressMode)
	return cmd
}
