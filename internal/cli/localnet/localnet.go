package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/app"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Commands() []feature.Command {
	return app.Commands(feature.Command{
		Section: feature.Developing,
		Rank:    20,
		Summary: "launch the browser-based LocalNet dashboard",
		New:     feature.Static(buildUI),
	})
}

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
	cli := app.CLI(viaDPM)
	for _, c := range Commands() {
		localnet.AddCommand(c.New(cli))
	}
	return localnet
}
