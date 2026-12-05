package dar

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/spf13/cobra"
)

var vetLedger darops.LedgerVetterDialer = darops.DialLedgerVetter

func buildVet() *cobra.Command {
	var (
		conn   connectFlags
		syncs  []string
		dryRun bool
	)
	cmd := &cobra.Command{
		Use:   "vet <main-package-id>",
		Short: "Vet an uploaded DAR on the synchronizers of a participant",
		Long: `Vet every package of an uploaded DAR on the targeted participant.

By default the DAR is vetted on every synchronizer the participant is
connected to. Pass --synchronizer (alias or id, repeatable) to choose.
Pass --dry-run to see which packages would be added without changing
anything; it also reports dependencies that are not vetted yet.

Requires --instance: vetting goes through the participant's Ledger API.

Exit codes:
  0  Vetted, or the dry run passed
  1  Invalid arguments
  4  RPC failed`,
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if conn.AdminHost != "" || conn.Instance == "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "dar vet: --instance is required; vetting goes through the Ledger API")
				return localnet.AsExitError(localnet.ExitUserError)
			}
			return runVetting(cmd, "dar vet", conn, darops.VettingRequest{
				Participant:   conn.Role,
				MainID:        args[0],
				Synchronizers: syncs,
				Vet:           true,
				DryRun:        dryRun,
			})
		},
	}
	conn.register(cmd)
	registerSynchronizerFlag(cmd, &syncs, "Synchronizer alias or id to vet on; repeatable. Empty vets on every connected synchronizer.")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Report what would change without vetting.")
	return cmd
}

func runVetting(cmd *cobra.Command, name string, conn connectFlags, req darops.VettingRequest) error {
	state, err := conn.instanceState()
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", name, err)
		return localnet.AsExitError(localnet.ExitUserError)
	}
	client, err := conn.connect(cmd.Context())
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", name, err)
		return localnet.AsExitError(localnet.ExitUserError)
	}
	defer func() { _ = client.Close() }()
	req.State = state
	changes, err := darops.UpdateVetting(cmd.Context(), client.Package, vetLedger, req)
	printVettingChanges(cmd.OutOrStdout(), req, changes)
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", name, err)
		var required *darops.SynchronizerRequiredError
		if errors.Is(err, ledger.ErrUnknownSynchronizer) || errors.As(err, &required) {
			return localnet.AsExitError(localnet.ExitUserError)
		}
		return localnet.AsExitError(localnet.ExitRuntimeFailure)
	}
	return nil
}

func printVettingChanges(out io.Writer, req darops.VettingRequest, changes []types.DARVettingChange) {
	verb, state := "vetted", "already vetted"
	switch {
	case req.Vet && req.DryRun:
		verb = "would vet"
	case !req.Vet && req.DryRun:
		verb, state = "would unvet", "not vetted"
	case !req.Vet:
		verb, state = "unvetted", "not vetted"
	}
	for _, c := range changes {
		where := req.Participant + "@" + c.Synchronizer
		if len(c.Added) == 0 && len(c.Removed) == 0 {
			_, _ = fmt.Fprintf(out, "%s is %s on %s\n", req.MainID, state, where)
			continue
		}
		_, _ = fmt.Fprintf(out, "%s %s on %s: %s\n", verb, req.MainID, where, packageChanges(c))
	}
}

func packageChanges(c types.DARVettingChange) string {
	parts := make([]string, 0, len(c.Added)+len(c.Removed))
	for _, p := range c.Added {
		parts = append(parts, "+"+packageLabel(p))
	}
	for _, p := range c.Removed {
		parts = append(parts, "-"+packageLabel(p))
	}
	return strings.Join(parts, ", ")
}

func packageLabel(p types.DARPackageRef) string {
	if p.Name == "" {
		return p.PackageID
	}
	if p.Version == "" {
		return p.Name
	}
	return p.Name + " " + p.Version
}
