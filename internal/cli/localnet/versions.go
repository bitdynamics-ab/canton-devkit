package localnet

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	"github.com/spf13/cobra"
)

// buildVersions returns the `localnet versions` Cobra command: the
// curated Splice catalogue cross-referenced against upstream tags,
// one status per row (see the Long help for the vocabulary). Network
// is optional — with `--offline` or on lookup failure we render the
// catalogue alone.
func buildVersions() *cobra.Command {
	var offline bool
	var format string

	cmd := &cobra.Command{
		Use:   "versions",
		Short: "List Splice versions supported by this DevKit + upstream",
		Long: `Lists every Splice version DevKit's curated catalogue knows about
plus every tag the upstream canton-network/splice repository currently
exposes.

Per-row status:
  supported       — catalogued; upstream pin matches.
  drifted         — catalogued; upstream tag was force-moved (security
                    signal — re-review the catalogue entry).
  available       — upstream has it; not yet in our catalogue.
                    Maintainers: scripts/add-splice-version.sh <tag>.
  catalogued-only — we still catalogue it; upstream no longer has it.

Pass --offline to skip the upstream lookup and print catalogue only.
Format flags: --format=text (default) or --format=json.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := ValidateFormat(format, "text", "json"); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			ctx := cmd.Context()

			if offline {
				return renderVersions(out, catalogueOnlyResponse(""), format)
			}
			rows, err := splice.CrossReferenceUpstream(ctx)
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
					"warning: upstream lookup failed (%v); showing catalogue only. Use --offline to silence.\n",
					err)
				return renderVersions(out, catalogueOnlyResponse("upstream lookup failed: "+err.Error()), format)
			}
			return renderVersions(out, versionsResponse(rows, true, ""), format)
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "skip upstream GitHub lookup; show catalogue only")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text or json")
	return cmd
}

func catalogueOnlyResponse(warning string) types.SpliceVersionsResponse {
	return versionsResponse(splice.CatalogueRows(), false, warning)
}

func versionsResponse(rows []splice.VersionStatus, fetched bool, warning string) types.SpliceVersionsResponse {
	return types.SpliceVersionsResponse{
		SchemaVersion:   types.SchemaVersion,
		LatestAlias:     splice.LatestAlias,
		Versions:        localnet.VersionEntries(rows, true),
		UpstreamFetched: fetched,
		UpstreamWarning: warning,
	}
}

func renderVersions(out io.Writer, resp types.SpliceVersionsResponse, format string) error {
	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(resp)
	}
	_, _ = fmt.Fprintf(out, "%-20s  %-15s  %-7s  %-10s  %-40s  %s\n",
		"TAG", "STATUS", "CHANNEL", "MAJOR", "COMMIT", "NOTE")
	for _, v := range resp.Versions {
		note := v.Note
		if v.ImageRepo != "" {
			if note != "" {
				note += "; "
			}
			note += "image_repo=" + v.ImageRepo
		}
		channel := v.Channel
		if channel == "" {
			channel = "stable"
		}
		_, _ = fmt.Fprintf(out, "%-20s  %-15s  %-7s  %-10s  %-40s  %s\n",
			v.Tag, v.Status, channel, v.Major, short(v.Commit), note)
	}
	return nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// ValidateFormat checks that got is one of allowed. Exported so the
// dar subcommands (internal/cli/localnet/dar) share the same
// validation as the in-package subcommands — keeps the error wording
// identical across every CLI surface that takes a --format flag.
func ValidateFormat(got string, allowed ...string) error {
	for _, a := range allowed {
		if got == a {
			return nil
		}
	}
	return fmt.Errorf("--format must be one of %s (got %q)", strings.Join(allowed, ","), got)
}
