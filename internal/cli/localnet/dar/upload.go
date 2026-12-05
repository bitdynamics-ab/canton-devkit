package dar

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	cdkdar "github.com/bitdynamics-ab/canton-devkit/internal/dar"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/spf13/cobra"
)

// dar upload — push a DAR to one or all participants of a
// named LocalNet via PackageService.UploadDar.
//
// `--all-participants` (with `--instance`) fans out to every known
// participant role (sv, app-provider, app-user) in sequence. Errors on
// one role don't abort the others; the command's final exit code
// reflects the worst observed outcome.
func buildUpload() *cobra.Command {
	var (
		conn   connectFlags
		vet    bool
		dry    bool
		desc   string
		sync   bool
		allPpt bool
		syncs  []string
	)
	cmd := &cobra.Command{
		Use:   "upload <dar-path>",
		Short: "Upload a DAR to one or all participants of a LocalNet",
		Long: `Upload a DAR file to a Canton participant. Optionally vet all
packages so they are ready for use immediately.

Targeting modes:
  --admin-host <h:p> --token <jwt>      direct, single participant
  --instance <name> --participant <p>   named LocalNet, single participant
  --instance <name> --all-participants  named LocalNet, all participants

For Splice LocalNet on default ports, app-user is localhost:2902,
app-provider localhost:3902, sv localhost:4902.

Vetting covers every synchronizer each selected participant is
connected to. Pass --synchronizer (alias or id, repeatable) to vet on
a subset; with --admin-host it takes synchronizer ids.

Exit codes:
  0  All targeted uploads succeeded (or dry run validated)
  1  Invalid arguments
  4  At least one RPC failed (auth, network, server-side rejection)`,
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := filepath.Abs(args[0])
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			// Bounded read — refuses DARs over MaxDARBytes before
			// allocating the buffer.
			data, err := cdkdar.ReadDARFile(path)
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "dar upload: %s\n", err)
				return localnet.AsExitError(localnet.ExitUserError)
			}

			roles, err := targetRoles(&conn, allPpt)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}

			worst := 0
			for _, role := range roles {
				rconn := conn
				if role != "" {
					rconn.Role = role
				}
				header := "participant"
				if role != "" {
					header = "participant=" + role
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "[%s]\n", header)

				code := uploadOnce(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(),
					&rconn, path, data, uploadOptions{desc: desc, vet: vet, sync: sync, dry: dry, synchronizers: syncs})
				if code > worst {
					worst = code
				}
			}
			if worst > 0 {
				return localnet.AsExitError(worst)
			}
			return nil
		},
	}
	conn.register(cmd)
	cmd.Flags().BoolVar(&allPpt, "all-participants", false,
		"Upload to all participant roles on --instance (sv, app-provider, app-user). Requires --instance.")
	cmd.Flags().BoolVar(&vet, "vet", true, "Vet all packages in the DAR after upload (default true).")
	cmd.Flags().BoolVar(&sync, "synchronize", false, "Wait for the vetting transaction to be observed before returning.")
	cmd.Flags().BoolVar(&dry, "dry-run", false, "Validate without uploading.")
	cmd.Flags().StringVar(&desc, "description", "", "Optional human-readable description recorded with the upload.")
	registerSynchronizerFlag(cmd, &syncs, "Synchronizer alias or id to vet on; repeatable. Default: every synchronizer each selected participant is connected to.")
	return cmd
}

type uploadOptions struct {
	desc          string
	vet           bool
	sync          bool
	dry           bool
	synchronizers []string
}

func uploadOnce(
	ctx context.Context,
	out, errw io.Writer,
	conn *connectFlags,
	path string,
	data []byte,
	opts uploadOptions,
) int {
	client, err := conn.connect(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "  dar upload: %s\n", err)
		return localnet.ExitUserError
	}
	defer func() { _ = client.Close() }()

	var targets []ledger.ConnectedSynchronizer
	if opts.vet || opts.dry {
		targets, err = conn.uploadTargets(ctx, opts.synchronizers)
		if err != nil {
			_, _ = fmt.Fprintf(errw, "  dar upload: %s\n", err)
			return localnet.ExitUserError
		}
	}
	participant := conn.participantLabel()

	if opts.dry {
		main, err := darops.Validate(ctx, client.Package, data, filepath.Base(path), targets)
		if err != nil {
			_, _ = fmt.Fprintf(errw, "  dry-run failed: %s\n", darops.WithSynchronizerHint(participant, err))
			return localnet.ExitRuntimeFailure
		}
		_, _ = fmt.Fprintf(out, "  validated — main package id: %s\n", main)
		return 0
	}

	res, err := darops.Upload(ctx, client.Package, darops.UploadRequest{
		DARs:          []darops.DARFile{{Bytes: data, Description: opts.desc}},
		Vet:           opts.vet,
		Synchronize:   opts.sync,
		Synchronizers: targets,
	})
	printUploaded(out, "  ", participant, res)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "  upload failed: %s\n", darops.WithSynchronizerHint(participant, err))
		return localnet.ExitRuntimeFailure
	}
	return 0
}

func targetRoles(conn *connectFlags, allPpt bool) ([]string, error) {
	if !allPpt {
		return []string{""}, nil
	}
	if conn.Instance == "" {
		return nil, fmt.Errorf("--all-participants requires --instance")
	}
	state, err := registry.Read(conn.Instance)
	if err != nil {
		return nil, fmt.Errorf("read instance %q: %w", conn.Instance, err)
	}
	return participants.Names(state), nil
}
