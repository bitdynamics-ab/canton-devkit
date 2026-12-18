package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/features/dar"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/doctor"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/env"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/observability"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/skills"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/snapshot"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/token"
	"github.com/bitdynamics-ab/canton-devkit/internal/features/versions"
	engine "github.com/bitdynamics-ab/canton-devkit/internal/localnet"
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
	localnet.AddCommand(UpCommand())
	localnet.AddCommand(StartCommand())
	localnet.AddCommand(StopCommand())
	localnet.AddCommand(DownCommand())
	localnet.AddCommand(RestartCommand())
	localnet.AddCommand(PauseCommand())
	localnet.AddCommand(ResumeCommand())
	localnet.AddCommand(RemoveCommand())

	// Inspection.
	localnet.AddCommand(StatusCommand())
	localnet.AddCommand(ListCommand())
	localnet.AddCommand(env.Command())
	localnet.AddCommand(doctor.Command(doctor.Deps{UIReachabilityCheck: engine.UIReachabilityCheck}))
	localnet.AddCommand(LogsCommand())
	localnet.AddCommand(env.CredsCommand())

	localnet.AddCommand(snapshot.Command())
	localnet.AddCommand(snapshot.RestoreCommand(snapshot.Deps{RestoreState: engine.RestoreState}))

	localnet.AddCommand(versions.Command())
	localnet.AddCommand(buildUI())

	localnet.AddCommand(skills.Command())

	// CLI ↔ Web UI parity (see CONTRIBUTING.md): every per-container
	// HTTP endpoint has a CLI mirror under `container <verb>`,
	// and the on-demand reconciler runs via `refresh`.
	localnet.AddCommand(ContainerCommand())
	localnet.AddCommand(RefreshCommand())
	obs := observability.Deps{
		ReadObservabilityState:       engine.ReadObservabilityState,
		SetObservability:             engine.SetObservability,
		InstanceObservabilityEnabled: engine.InstanceObservabilityEnabled,
		SharedPrometheusEndpoint:     engine.SharedPrometheusEndpoint,
		SharedGrafanaURL:             engine.SharedGrafanaURL,
	}
	localnet.AddCommand(observability.MetricsCommand(obs))
	localnet.AddCommand(observability.Command(obs))

	localnet.AddCommand(ledger.ContractsCommand())
	localnet.AddCommand(ledger.TxCommand())

	// DAR admin and Token Standard commands live in their own
	// subpackages, each owning its command tree.
	localnet.AddCommand(dar.Command(viaDPM))
	localnet.AddCommand(token.Command(token.Deps{
		PutParty:      engine.PutParty,
		DeleteParty:   engine.DeleteParty,
		SeedRoleParty: engine.SeedRoleParty,
		PutToken:      engine.PutToken,
	}))

	return localnet
}
