package snapshot

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{
			{Section: feature.Lifecycle, Rank: 90, Summary: "capture a LocalNet snapshot to a tarball", New: func(feature.CLI) *cobra.Command { return Command(deps) }},
			{Section: feature.Lifecycle, Rank: 100, Summary: "restore a LocalNet snapshot from a tarball", New: func(feature.CLI) *cobra.Command { return RestoreCommand(deps) }},
		},
		Mount:      func(mux *http.ServeMux, h feature.HTTP) { Mount(mux, h.Hub, deps) },
		Operations: []progress.Operation{snapshotOperation, restoreOperation},
	}
}
