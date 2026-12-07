package localnet

import (
	"fmt"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/spf13/cobra"
)

func buildUp() *cobra.Command {
	opts := &localnet.UpOptions{}
	cmd := &cobra.Command{
		Use:   "up [name]",
		Short: "Create and start a Canton LocalNet instance (Splice LocalNet)",
		Long: fmt.Sprintf(`Start a Canton LocalNet instance backed by Splice LocalNet.

Exit codes:
  0  Success
  1  Invalid arguments / unsupported version
  2  Docker preflight failure
  3  Timeout / interrupted
  4  Runtime failure (fetch, compose-up, health check)

Supported Splice versions: %s
"latest" resolves to %s.`,
			strings.Join(splice.Supported(), ", "), splice.LatestAlias),
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := instancename.ResolveName(cmd, args)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			opts.Name = name
			if err := instancename.ValidateName(opts.Name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := localnet.ValidateObservabilityMode(opts.ObservabilityMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			// TextProgress renders RunUp's typed step events as
			// terminal lines (the Web UI handler passes an
			// SSEProgress instead). NewTextProgress auto-detects
			// TTY vs plain output (pipes, CI).
			prog := localnet.NewTextProgress(
				cmd.OutOrStdout(), cmd.ErrOrStderr())
			return exitcode.AsExitError(
				localnet.RunUp(cmd.Context(), prog, opts))
		},
	}
	cmd.Flags().StringVar(&opts.Name, "name", "",
		"Identifier for this LocalNet instance (DNS label: lowercase a-z, 0-9, hyphens; no leading/trailing hyphen; 1-63 chars). Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&opts.Version, "version", "latest",
		"Splice LocalNet release tag.")
	cmd.Flags().BoolVar(&opts.AllowUncurated, "allow-uncurated", false,
		"Allow --version tags not in the curated DevKit catalogue. "+
			"DevKit will resolve the tag against the upstream Splice GitHub "+
			"repo and proceed. The resulting LocalNet is not tested by "+
			"DevKit — use for prereleases / alphas at your own risk.")
	cmd.Flags().StringSliceVar(&opts.Profiles, "profile", nil,
		"Docker compose profiles to enable. "+
			"`--profile prometheus` and `--profile grafana` can be enabled "+
			"independently to control each observability sidecar separately; "+
			"`--profile observability` (legacy umbrella) activates both at once. "+
			"Each adds ~250-350 MiB; host ports are allocated and persisted so "+
			"re-up preserves bookmarked URLs. Repeatable for multiple profiles.")
	cmd.Flags().StringVar((*string)(&opts.ObservabilityMode), "observability-mode", "",
		"With an observability profile, choose the sidecar stack: `auto` (default) "+
			"serves metrics from the host-shared Prometheus+Grafana and skips the "+
			"redundant per-instance overlay when that stack is reachable; `shared` "+
			"forces shared-only; `per-instance` forces a dedicated overlay.")
	cmd.Flags().IntVar(&opts.PortBase, "port-base", 0,
		"Pin host ports deterministically from this base instead of auto-allocating "+
			"(e.g. --port-base 20000 → each service gets base+N). Use for reproducible "+
			"multi-instance or CI layouts; every derived port must be free or `up` fails "+
			"fast (no silent fallback). 0 (default) = auto-allocate with stable reuse.")
	return cmd
}
