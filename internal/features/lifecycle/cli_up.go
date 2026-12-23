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
		applyRestart bool
		recreate     bool
		file         string
	)
	configVersion, _ := localnetconfig.DefaultSpliceVersion()
	cmd := &cobra.Command{
		Use:   "up [name]",
		Short: "Create and start a Canton LocalNet instance (Splice LocalNet)",
		Long: fmt.Sprintf(`Start a Canton LocalNet instance backed by Splice LocalNet.

--file (-f) creates the instance from a LocalNet config, a file that declares
its validators and synchronizers (write one with localnet config init), or
from a built-in config: default or multi-sync. Without a name argument or
--name, the instance takes the file's name. After the services are healthy,
up provisions what the file declares: it creates the parties, users and
wallets, taps Amulet until each party holds its declared amulets, and builds,
uploads and vets the packages. --skip-provision leaves all of that out. When
provisioning fails, the services stay up, and running up again creates what
is missing. If you change the file to fix the cause, pass it again with
--file.

Then up verifies the instance against the file, as localnet config verify
does, and fails when a declared item is missing or a party holds less than
its declared amulets. The instance keeps running so you can look at it.
--skip-verify leaves this out, and so does --skip-provision when the file
declares parties, users or packages.

The instance keeps a copy of the file. A later up without --file uses that
copy, and so does start when it has to run up again, for example because the
containers were removed. restart keeps the containers as they are and does
not read the copy. On an existing instance, up compares a changed file with
what it applied before. New parties, users, packages and vetting need no
flag, and localnet config apply adds them to an instance while it runs.
--apply-restart also applies changes that replace the containers, such as a
new validator or synchronizer, and keeps the ledger data. --recreate removes
the containers and volumes first, for changes that need a new ledger, such as
a removed validator or another spliceVersion. Both take a running instance
down themselves; without the flag, up lists such changes and refuses them.

A file with a remote block is refused unless --ignore-remote starts it on
this machine; a later up without --file then needs no flag.

Exit codes:
  0  Success
  1  Invalid arguments / unsupported version / a LocalNet config that is not
     valid or that needs --apply-restart or --recreate
  2  Docker preflight failure, or a port the instance needs is in use
  3  Timeout / interrupted
  4  Runtime failure (fetch, compose-up, health check, provisioning)
  5  The instance does not match its LocalNet config

Supported Splice versions: %s
"latest" resolves to %s. A LocalNet config without a spliceVersion creates
a new instance on %s, the newest version qualified for LocalNet configs.`,
			strings.Join(splice.Supported(), ", "), splice.LatestAlias, configVersion),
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
			opts.Config, opts.ApplyRestart, opts.Recreate = in, applyRestart, recreate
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
			prog := progress.NewProgress(progressMode, types.OperationUp, opts.Name,
				cmd.OutOrStdout(), cmd.ErrOrStderr())
			return exitcode.AsExitError(
				RunUp(cmd.Context(), prog, opts))
		},
	}
	cmd.Flags().StringVar(&req.Name, "name", "",
		"Identifier for this LocalNet instance (DNS label: lowercase a-z, 0-9, hyphens; no leading/trailing hyphen; 1-63 chars). Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&req.Version, "version", "",
		"Splice LocalNet release tag. Defaults to the instance's current version, or latest for a new instance. "+
			"With --file, it must match the file's spliceVersion when the file has one; without either, "+
			"a new instance runs the newest version qualified for LocalNet configs.")
	cmd.Flags().BoolVar(&req.AllowUncurated, "allow-uncurated", false,
		"Allow --version tags not in the curated DevKit catalogue. "+
			"DevKit will resolve the tag against the upstream Splice GitHub "+
			"repo and proceed. The resulting LocalNet is not tested by "+
			"DevKit — use for prereleases / alphas at your own risk.")
	cmd.Flags().StringSliceVar(&req.Profiles, "profile", nil,
		"Docker compose profiles to enable. "+
			"`--profile prometheus` and `--profile grafana` can be enabled "+
			"independently to control each observability sidecar separately; "+
			"`--profile observability` (legacy umbrella) activates both at once. "+
			"Each adds ~250-350 MiB; host ports are allocated and persisted so "+
			"re-up preserves bookmarked URLs. Repeatable for multiple profiles.")
	cmd.Flags().StringVar(&req.ObservabilityMode, "observability-mode", "",
		"With an observability profile, choose the sidecar stack: `auto` (default) "+
			"serves metrics from the host-shared Prometheus+Grafana and skips the "+
			"redundant per-instance overlay when that stack is reachable; `shared` "+
			"forces shared-only; `per-instance` forces a dedicated overlay.")
	cmd.Flags().IntVar(&req.PortBase, "port-base", 0,
		"Pin host ports deterministically from this base instead of auto-allocating "+
			"(e.g. --port-base 20000 → each service gets base+N). Use for reproducible "+
			"multi-instance or CI layouts; every derived port must be free or `up` fails "+
			"fast (no silent fallback). 0 (default) = auto-allocate with stable reuse.")
	cmd.Flags().StringVarP(&file, "file", "f", "",
		"LocalNet config to create the instance from, or a built-in one: default or multi-sync. "+
			"The file sets the validators, synchronizers and basePort, so it cannot be combined "+
			"with --port-base.")
	cmd.Flags().BoolVar(&req.IgnoreRemote, "ignore-remote", false,
		"Start a LocalNet config that has a remote block on this machine. Use it on the remote host itself.")
	cmd.Flags().BoolVar(&applyRestart, "apply-restart", false,
		"Apply changes of the LocalNet config that replace the containers of the instance, such as a new validator or synchronizer. "+
			"Keeps the ledger data.")
	cmd.Flags().BoolVar(&recreate, "recreate", false,
		"Remove the containers and volumes of the instance first, including its ledger data, then create it again from its LocalNet config.")
	cmd.Flags().BoolVar(&req.SkipProvision, "skip-provision", false,
		"Start the nodes of the LocalNet config without creating its parties, users, wallets, Amulet balances and packages. "+
			"A later up without this flag creates them.")
	cmd.Flags().BoolVar(&req.SkipVerify, "skip-verify", false,
		"Do not verify the instance against its LocalNet config after up.")
	progress.AddFlag(cmd, &progressMode)
	return cmd
}

func upName(cmd *cobra.Command, args []string, in *localnetconfig.Input) (string, error) {
	named := len(args) > 0 && strings.TrimSpace(args[0]) != "" || cmd.Flags().Changed("name")
	if !named && in != nil {
		if name := localnetconfig.InstanceName(in.YAML); name != "" {
			return name, nil
		}
	}
	name, err := instancename.ResolveName(cmd, args)
	if err != nil && !named && in != nil {
		return "", fmt.Errorf("%w, or set name in the LocalNet config", err)
	}
	return name, err
}
