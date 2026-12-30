package dar

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"github.com/spf13/cobra"
)

func buildUpload() *cobra.Command {
	var (
		conn          connectFlags
		vet           bool
		dry           bool
		desc          string
		sync          bool
		allValidators bool
	)
	cmd := &cobra.Command{
		Use:   "upload <dar-path>",
		Short: "Upload a DAR to one or all participants of a LocalNet",
		Long: `Upload a DAR file to a Canton participant. Optionally vet all
packages so they are ready for use immediately.

Targeting modes:
  --admin-host <h:p> --token <jwt>      direct, single participant
  --instance <name> --validator <v>     named LocalNet, single validator
  --instance <name> --all-validators    named LocalNet, all validators

For Splice LocalNet on default ports, app-user is localhost:2902,
app-provider localhost:3902, sv localhost:4902.

With --instance, the packages are vetted on every synchronizer that the
validator is connected to.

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
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			data, err := darfile.ReadDARFile(path)
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "dar upload: %s\n", err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}

			roles, err := targetRoles(&conn, allValidators)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}

			worst := 0
			for _, role := range roles {
				rconn := conn
				if role != "" {
					rconn.Role = role
				}
				header := "validator"
				if role != "" {
					header = "validator=" + role
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "[%s]\n", header)

				code := uploadOnce(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(),
					&rconn, path, data, desc, vet, sync, dry)
				if code > worst {
					worst = code
				}
			}
			if worst > 0 {
				return exitcode.AsExitError(worst)
			}
			return nil
		},
	}
	conn.register(cmd)
	cmd.Flags().BoolVar(&allValidators, "all-validators", false,
		"Upload to every validator on --instance. Requires --instance.")
	cmd.Flags().BoolVar(&allValidators, "all-participants", false, "Alias for --all-validators.")
	_ = cmd.Flags().MarkHidden("all-participants")
	cmd.Flags().BoolVar(&vet, "vet", true, "Vet all packages in the DAR after upload (default true).")
	cmd.Flags().BoolVar(&sync, "synchronize", false, "Wait for the vetting transaction to be observed before returning.")
	cmd.Flags().BoolVar(&dry, "dry-run", false, "Validate without uploading.")
	cmd.Flags().StringVar(&desc, "description", "", "Optional human-readable description recorded with the upload.")
	return cmd
}

func uploadOnce(
	ctx context.Context,
	out, errw io.Writer,
	conn *connectFlags,
	path string,
	data []byte,
	desc string,
	vet, sync, dry bool,
) int {
	client, err := conn.connect(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "  dar upload: %s\n", err)
		return exitcode.ExitUserError
	}
	defer func() { _ = client.Close() }()

	if dry {
		mainID, err := darops.Validate(ctx, client.Package, &adminproto.ValidateDarRequest{
			Data:     data,
			Filename: filepath.Base(path),
		}, conn.synchronizers)
		if err != nil {
			_, _ = fmt.Fprintf(errw, "  dry-run failed: %s\n", err)
			return exitcode.ExitRuntimeFailure
		}
		_, _ = fmt.Fprintf(out, "  validated — main package id: %s\n", mainID)
		return 0
	}

	ids, err := darops.Upload(ctx, client.Package, &adminproto.UploadDarRequest{
		Dars: []*adminproto.UploadDarRequest_UploadDarData{{
			Bytes:       data,
			Description: optString(desc),
		}},
		VetAllPackages:     vet,
		SynchronizeVetting: sync,
	}, conn.synchronizers)
	for _, id := range ids {
		_, _ = fmt.Fprintf(out, "  uploaded: %s\n", id)
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "  upload failed: %s\n", err)
		return exitcode.ExitRuntimeFailure
	}
	return 0
}

func targetRoles(conn *connectFlags, allValidators bool) ([]string, error) {
	if !allValidators {
		return []string{""}, nil
	}
	if conn.Instance == "" {
		return nil, fmt.Errorf("--all-validators requires --instance")
	}
	state, err := registry.Read(conn.Instance)
	if err != nil {
		return nil, fmt.Errorf("read instance %q: %w", conn.Instance, err)
	}
	return participants.Names(state), nil
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
