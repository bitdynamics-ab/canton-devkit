package app

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

//go:generate go run ../../scripts/dune/wire

func Commands(extra ...feature.Command) []feature.Command {
	var commands []feature.Command
	for _, f := range features() {
		commands = append(commands, f.Commands...)
	}
	commands = append(commands, extra...)
	slices.SortStableFunc(commands, func(a, b feature.Command) int {
		return cmp.Or(cmp.Compare(a.Section, b.Section), cmp.Compare(a.Rank, b.Rank))
	})
	return commands
}

func CLI(viaDPM bool) feature.CLI {
	return feature.CLI{ViaDPM: viaDPM, Profiles: Profiles()}
}

func Mount(mux *http.ServeMux, hub *stream.Hub) {
	h := feature.HTTP{Hub: hub, Profiles: Profiles()}
	for _, f := range features() {
		if f.Mount != nil {
			f.Mount(mux, h)
		}
	}
}

func Profiles() []string {
	var profiles []string
	for _, f := range features() {
		profiles = append(profiles, f.Profiles...)
	}
	return profiles
}

func Screens() []feature.Screen {
	var screens []feature.Screen
	for _, f := range features() {
		screens = append(screens, f.Screens...)
	}
	return screens
}

func Operations() []progress.Operation {
	var operations []progress.Operation
	for _, f := range features() {
		operations = append(operations, f.Operations...)
	}
	return operations
}

func StartBackground(ctx context.Context) {
	for _, f := range features() {
		if f.Background != nil {
			f.Background(ctx)
		}
	}
}
