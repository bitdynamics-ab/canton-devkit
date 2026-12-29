package lifecycle

import (
	"fmt"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/instancename"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	"github.com/spf13/cobra"
)

func UpCommand(knownProfiles []string) *cobra.Command {
	var (
		req          types.CreateInstanceRequest
		progressMode string
		file         string
	)
	cmd := &cobra.Command{
		Use:   "up [name]",
		Short: "Create and start a Canton LocalNet instance (Splice LocalNet)",
		Long: fmt.Sprintf(`Start a Canton LocalNet instance backed by Splice LocalNet.

--file (-f) starts the validators and synchronizers that a LocalNet config
file declares, and creates its parties, users, balances, packages and
vetting. Write a file with 'localnet config init', or name a built-in one:
default or multi-sync. An existing file or folder with that name is used
instead of the built-in. Without a name argument or --name, the instance
takes the file's name.

Only what is missing is created. If something cannot be created, the
containers keep running; fix the cause and run up again. Daml projects in
the file are built with dpm or daml before any container starts. At the end,
up checks the LocalNet against the file, like 'localnet config verify'.

The instance keeps a copy of the file, and later runs of up and start use it.
Changes to the file that need a restart or a new ledger are listed and
refused.

Exit codes:
  0  Success
  1  Invalid arguments / unsupported version / a LocalNet config file that is
     not valid or changes what up cannot apply / a package that cannot be
     built or read
  2  Docker preflight failure, or a port the instance needs is in use
  3  Timeout / interrupted
  4  Runtime failure (fetch, compose-up, health check, creating what the
     LocalNet config file declares)
  5  The LocalNet is running, but it does not match its config file

Supported Splice versions: %s
"latest" resolves to %s.`,
			strings.Join(splice.Supported(), ", "), splice.LatestAlias),
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var in *localnetconfig.Input
			if cmd.Flags().Changed("file") {
				var err error
				if in, err = localnetconfig.ReadInput(file); err != nil {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
					return exitcode.AsExitError(exitcode.ExitUserError)
				}
			}
			name, err := upName(cmd, args, in)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			req.Name = name
			opts := upOptionsFromRequest(req, knownProfiles)
			opts.Config = in
			if err := instancename.ValidateName(opts.Name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := ValidateObservabilityMode(opts.ObservabilityMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			if err := progress.ValidateProgressMode(progressMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			prog := progress.NewProgress(progressMode, upOperation.Name, opts.Name,
				progress.NewTextProgress(cmd.OutOrStdout(), cmd.ErrOrStderr()))
			return exitcode.AsExitError(
				RunUp(cmd.Context(), prog, opts))
		},
	}
	cmd.Flags().StringVar(&req.Name, "name", "",
		"Identifier for this LocalNet instance (DNS label: lowercase a-z, 0-9, hyphens; no leading/trailing hyphen; 1-63 chars). Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&req.Version, "version", "",
		"Splice LocalNet release tag. Defaults to the instance's current version, or latest for a new instance. "+
			"With --file, a new instance uses the version in the file, or the newest one that is qualified for config files.")
	cmd.Flags().BoolVar(&req.AllowUncurated, "allow-uncurated", false,
		"Allow --version tags not in the curated DevKit catalogue. "+
			"DevKit will resolve the tag against the upstream Splice GitHub "+
			"repo and proceed. The resulting LocalNet is not tested by "+
			"DevKit — use for prereleases / alphas at your own risk.")
	cmd.Flags().StringSliceVar(&req.Profiles, "profile", nil,
		"Docker compose profiles to enable. "+
			"'--profile prometheus' and '--profile grafana' can be enabled "+
			"independently to control each observability sidecar separately; "+
			"'--profile observability' (legacy umbrella) activates both at once. "+
			"Each adds ~250-350 MiB; host ports are allocated and persisted so "+
			"re-up preserves bookmarked URLs. Repeatable for multiple profiles.")
	cmd.Flags().StringVar(&req.ObservabilityMode, "observability-mode", "",
		"With an observability profile, choose the sidecar stack: 'auto' (default) "+
			"serves metrics from the host-shared Prometheus+Grafana and skips the "+
			"redundant per-instance overlay when that stack is reachable; 'shared' "+
			"forces shared-only; 'per-instance' forces a dedicated overlay.")
	cmd.Flags().IntVar(&req.PortBase, "port-base", 0,
		"Pin host ports deterministically from this base instead of auto-allocating "+
			"(e.g. --port-base 20000 → each service gets base+N). Use for reproducible "+
			"multi-instance or CI layouts; every derived port must be free or 'up' fails "+
			"fast (no silent fallback). 0 (default) = auto-allocate with stable reuse.")
	cmd.Flags().StringVarP(&file, "file", "f", "",
		"LocalNet config file to start from, or a built-in one: default or multi-sync. "+
			"The file sets the ports with basePort, so it cannot be combined with --port-base.")
	progress.AddFlag(cmd, &progressMode)
	return cmd
}

func upName(cmd *cobra.Command, args []string, in *localnetconfig.Input) (string, error) {
	if in != nil && len(args) == 0 && !cmd.Flags().Changed("name") {
		if name := localnetconfig.InstanceName(in.YAML); name != "" {
			return name, nil
		}
	}
	return instancename.ResolveName(cmd, args)
}
