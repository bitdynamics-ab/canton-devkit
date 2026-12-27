package lifecycle

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/sidecars"
	"github.com/spf13/cobra"
)

func Feature() feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Lifecycle, Rank: 10, Summary: "create and start a named LocalNet with preflight checks and readiness wait", New: func(c feature.CLI) *cobra.Command { return UpCommand(c.Profiles) }},
			{Section: feature.Lifecycle, Rank: 20, Summary: "start a stopped LocalNet (creates it if it doesn't exist)", New: feature.Static(StartCommand)},
			{Section: feature.Lifecycle, Rank: 30, Summary: "gracefully stop a running LocalNet and keep it restartable", New: feature.Static(StopCommand)},
			{Section: feature.Lifecycle, Rank: 40, Summary: "stop services and remove runtime containers", New: feature.Static(DownCommand)},
			{Section: feature.Lifecycle, Rank: 50, Summary: "restart services in place without removing containers", New: feature.Static(RestartCommand)},
			{Section: feature.Lifecycle, Rank: 60, Summary: "pause a running LocalNet", New: feature.Static(PauseCommand)},
			{Section: feature.Lifecycle, Rank: 70, Summary: "resume a paused LocalNet", New: feature.Static(ResumeCommand)},
			{Section: feature.Lifecycle, Rank: 80, Summary: "remove instance state, containers, and volumes", New: feature.Static(RemoveCommand)},
			{Section: feature.Lifecycle, Rank: 110, Summary: "services, endpoints, identities, version", New: feature.Static(StatusCommand)},
			{Section: feature.Lifecycle, Rank: 120, Summary: "tail or follow service logs with filters", New: feature.Static(LogsCommand)},
			{Section: feature.Lifecycle, Rank: 150, Summary: "discover devkit-managed LocalNets on this host", New: feature.Static(ListCommand)},
			{Section: feature.Lifecycle, Rank: 170, Summary: "refresh saved instance status from running services", New: feature.Static(RefreshCommand)},
			{Section: feature.Developing, Rank: 30, Summary: "inspect, restart, and tail individual containers", New: feature.Static(ContainerCommand)},
		},
		Screens: []feature.Screen{
			{Name: "instances", Pages: []string{"/", "/wallet"}, Routes: []string{"/api/instances"}},
		},
		Mount:      func(mux *http.ServeMux, h feature.HTTP) { Mount(mux, h.Hub, h.Profiles) },
		Profiles:   append(sidecars.Profiles(), TokensV2ProfileName),
		Operations: []progress.Operation{upOperation, downOperation},
		Background: StartReconciler,
	}
}
