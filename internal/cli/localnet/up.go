package localnet

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/spf13/cobra"
)

func buildUp() *cobra.Command {
	var (
		req          types.CreateInstanceRequest
		progressMode string
		topologyArg  string
		applyRestart bool
		recreate     bool
		ignoreRemote bool
	)
	cmd := &cobra.Command{
		Use:   "up [name]",
		Short: "Create and start a Canton LocalNet instance (Splice LocalNet)",
		Long: fmt.Sprintf(`Start a Canton LocalNet instance backed by Splice LocalNet.

--topology (-f) creates the instance from a topology file (write one with
localnet topology init) or from a built-in profile: default or multi-sync.
Without a name argument or --name, the instance takes the file's name. A
file with a remote block is refused: up runs a LocalNet on this machine only.
On the remote host itself, --ignore-remote starts it there; the instance then
replays and applies that file without the flag.
A later up without --topology replays the instance's saved topology. On an
existing instance, up applies a changed topology only when the change needs no
restart and no new instance; it refuses other changes and lists them.
--apply-restart applies changes that recreate the containers, such as a new
validator, and keeps the ledger data; --recreate deletes the instance's
containers and volumes first, for changes such as a removed validator.
After the services are healthy, up provisions the topology's parties, users
and wallets, taps Amulet until each party holds its declared amulets, and
builds, uploads and vets its packages; --skip-provision leaves all of that
out. Then up verifies the topology against the running instance, as
localnet topology verify does, and fails when a declared item is missing or
a party holds less than its declared amulets. The instance keeps running so
you can look at it; --skip-verify leaves the verify step out, and so does
--skip-provision when the topology declares parties, users or packages.

Exit codes:
  0  Success
  1  Invalid arguments / unsupported version
  2  Docker preflight failure
  3  Timeout / interrupted
  4  Runtime failure (fetch, compose-up, health check)
  5  The topology does not verify

Supported Splice versions: %s
"latest" resolves to %s.`,
			strings.Join(splice.Supported(), ", "), splice.LatestAlias),
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var in *localnet.TopologyInput
			if topologyArg != "" {
				var err error
				if in, err = topologyInput(topologyArg); err != nil {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
					return localnet.AsExitError(localnet.ExitUserError)
				}
			}
			name, err := upName(cmd, args, in)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			req.Name, req.IgnoreRemote = name, ignoreRemote
			opts := localnet.UpOptionsFromRequest(req)
			opts.Topology = in
			opts.ApplyRestart, opts.Recreate = applyRestart, recreate
			if err := localnet.ValidateName(opts.Name); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if err := localnet.ValidateObservabilityMode(opts.ObservabilityMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			if err := localnet.ValidateProgressMode(progressMode); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return localnet.AsExitError(localnet.ExitUserError)
			}
			prog := localnet.NewProgress(progressMode, types.OperationUp, opts.Name,
				cmd.OutOrStdout(), cmd.ErrOrStderr())
			return localnet.AsExitError(
				localnet.RunUp(cmd.Context(), prog, opts))
		},
	}
	cmd.Flags().StringVar(&req.Name, "name", "",
		"Identifier for this LocalNet instance (DNS label: lowercase a-z, 0-9, hyphens; no leading/trailing hyphen; 1-63 chars). Can also be passed as a positional argument.")
	cmd.Flags().StringVar(&req.Version, "version", "",
		"Splice LocalNet release tag. Defaults to the instance's current version, or latest for a new instance.")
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
			"re-up preserves bookmarked URLs. "+
			"`--profile multi-sync` (Splice 0.8 or later) bootstraps an app-synchronizer "+
			"next to the Global Synchronizer and connects app-provider and app-user to it. "+
			"Repeatable for multiple profiles.")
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
	cmd.Flags().StringVarP(&topologyArg, "topology", "f", "",
		"Topology file to create the instance from, or a built-in profile: default or multi-sync. "+
			"The topology sets the validators, synchronizers and basePort, so it cannot be combined "+
			"with --port-base or --profile multi-sync.")
	cmd.Flags().BoolVar(&req.SkipProvision, "skip-provision", false,
		"Start the topology's nodes without provisioning its parties, users, wallets, funding or packages.")
	cmd.Flags().BoolVar(&req.SkipVerify, "skip-verify", false,
		"Do not verify the topology against the running instance after up.")
	cmd.Flags().BoolVar(&applyRestart, "apply-restart", false,
		"Apply topology changes that recreate the containers, such as a new validator or synchronizer. "+
			"A running instance is stopped first; its volumes and ledger data are kept.")
	cmd.Flags().BoolVar(&recreate, "recreate", false,
		"Remove the instance's containers and volumes, including its ledger data, then create it again from the topology. "+
			"Needed for changes such as a removed validator or another spliceVersion.")
	cmd.Flags().BoolVar(&ignoreRemote, "ignore-remote", false,
		"Start a topology that has a remote block on this machine. Use it on the remote host itself.")
	addProgressFlag(cmd, &progressMode)
	return cmd
}

func upName(cmd *cobra.Command, args []string, in *localnet.TopologyInput) (string, error) {
	named := len(args) > 0 && strings.TrimSpace(args[0]) != "" || cmd.Flags().Changed("name")
	if !named && in != nil {
		if name := localnet.TopologyName(in.YAML); name != "" {
			return name, nil
		}
	}
	name, err := resolveName(cmd, args)
	if err != nil && !named && in != nil {
		return "", fmt.Errorf("%w, or set name in the topology file", err)
	}
	return name, err
}

func topologyInput(arg string) (*localnet.TopologyInput, error) {
	if _, err := os.Stat(arg); errors.Is(err, fs.ErrNotExist) && slices.Contains(topology.Builtins(), arg) {
		data, err := topology.BuiltinYAML(arg)
		if err != nil {
			return nil, err
		}
		return &localnet.TopologyInput{YAML: data, Source: localnet.BuiltinTopologySource + arg, Project: topology.CurrentProject()}, nil
	}
	data, err := os.ReadFile(arg)
	if err != nil {
		return nil, fmt.Errorf("read the topology: %w", err)
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return nil, err
	}
	return &localnet.TopologyInput{YAML: data, Source: abs, Dirs: topologyDirs(arg), Project: topology.CurrentProject()}, nil
}
