package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/cli/localnet/dar"
	"github.com/bitdynamics-ab/canton-devkit/internal/cli/localnet/token"
	"github.com/spf13/cobra"
)

// Build wires the `localnet` command tree. viaDPM is true when the binary
// was launched by DPM (`dpm localnet …`); it lets subcommands hide flags
// that don't apply under DPM (e.g. `dar build-upload --project`, since
// `dpm localnet` only runs inside a Daml project).
func Build(viaDPM bool) *cobra.Command {
	localnet := &cobra.Command{
		Use:   "localnet",
		Short: "Manage Canton LocalNet instances",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				_ = cmd.Help()
				return fmt.Errorf("unknown localnet command %q", args[0])
			}
			return cmd.Help()
		},
	}

	// Lifecycle. The trio start/stop/down mirrors Docker Compose:
	// stop = graceful halt (containers kept), start = resume them,
	// down = remove containers. pause/resume freeze without stopping.
	localnet.AddCommand(buildUp())
	localnet.AddCommand(buildStart())
	localnet.AddCommand(buildStop())
	localnet.AddCommand(buildDown())
	localnet.AddCommand(buildRestart())
	localnet.AddCommand(buildPause())
	localnet.AddCommand(buildResume())
	localnet.AddCommand(buildRemove())

	// Inspection.
	localnet.AddCommand(buildStatus())
	localnet.AddCommand(buildList())
	localnet.AddCommand(buildEnv())
	localnet.AddCommand(buildDoctor())
	localnet.AddCommand(buildCheck())
	localnet.AddCommand(buildLogs())
	localnet.AddCommand(buildCreds())
	localnet.AddCommand(buildParticipants())
	localnet.AddCommand(buildTunnelPlan())

	localnet.AddCommand(buildSnapshot())
	localnet.AddCommand(buildRestore())

	localnet.AddCommand(buildVersions())
	localnet.AddCommand(buildTopology())
	localnet.AddCommand(buildUI())

	// AI-agent skill docs. The same embedded docs back the
	// Web UI Agent Skills screen.
	localnet.AddCommand(buildSkills())

	// CLI ↔ Web UI parity (see CONTRIBUTING.md): every per-container
	// HTTP endpoint has a CLI mirror under `container <verb>`,
	// and the on-demand reconciler runs via `refresh`.
	localnet.AddCommand(buildContainer())
	localnet.AddCommand(buildRefresh())
	localnet.AddCommand(buildMetrics())
	localnet.AddCommand(buildObservability())

	localnet.AddCommand(buildContracts())
	localnet.AddCommand(buildTx())

	// DAR admin and Token Standard commands live in their own
	// subpackages, each owning its command tree.
	localnet.AddCommand(dar.Build(viaDPM))
	localnet.AddCommand(token.Build())

	return localnet
}
