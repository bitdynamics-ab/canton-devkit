package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/features/dar"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/doctor"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/env"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/lifecycle"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/observability"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/skills"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/snapshot"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/token"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/versions"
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
	localnet.AddCommand(lifecycle.UpCommand())
	localnet.AddCommand(lifecycle.StartCommand())
	localnet.AddCommand(lifecycle.StopCommand())
	localnet.AddCommand(lifecycle.DownCommand())
	localnet.AddCommand(lifecycle.RestartCommand())
	localnet.AddCommand(lifecycle.PauseCommand())
	localnet.AddCommand(lifecycle.ResumeCommand())
	localnet.AddCommand(lifecycle.RemoveCommand())

	// Inspection.
	localnet.AddCommand(lifecycle.StatusCommand())
	localnet.AddCommand(lifecycle.ListCommand())
	localnet.AddCommand(env.Command())
	localnet.AddCommand(doctor.Command(doctor.Deps{UIReachabilityCheck: lifecycle.UIReachabilityCheck}))
	localnet.AddCommand(lifecycle.LogsCommand())
	localnet.AddCommand(env.CredsCommand())

	localnet.AddCommand(snapshot.Command())
	localnet.AddCommand(snapshot.RestoreCommand(snapshot.Deps{RestoreState: lifecycle.RestoreState}))

	localnet.AddCommand(versions.Command())
	localnet.AddCommand(buildUI())

	localnet.AddCommand(skills.Command())

	// CLI ↔ Web UI parity (see CONTRIBUTING.md): every per-container
	// HTTP endpoint has a CLI mirror under `container <verb>`,
	// and the on-demand reconciler runs via `refresh`.
	localnet.AddCommand(lifecycle.ContainerCommand())
	localnet.AddCommand(lifecycle.RefreshCommand())
	obs := observability.Deps{
		ReadObservabilityState:       lifecycle.ReadObservabilityState,
		SetObservability:             lifecycle.SetObservability,
		InstanceObservabilityEnabled: lifecycle.InstanceObservabilityEnabled,
		SharedPrometheusEndpoint:     lifecycle.SharedPrometheusEndpoint,
		SharedGrafanaURL:             lifecycle.SharedGrafanaURL,
	}
	localnet.AddCommand(observability.MetricsCommand(obs))
	localnet.AddCommand(observability.Command(obs))

	localnet.AddCommand(ledger.ContractsCommand())
	localnet.AddCommand(ledger.TxCommand())

	// DAR admin and Token Standard commands live in their own
	// subpackages, each owning its command tree.
	localnet.AddCommand(dar.Command(viaDPM))
	localnet.AddCommand(token.Command(token.Deps{
		PutParty:      lifecycle.PutParty,
		DeleteParty:   lifecycle.DeleteParty,
		SeedRoleParty: lifecycle.SeedRoleParty,
		PutToken:      lifecycle.PutToken,
	}))

	return localnet
}
