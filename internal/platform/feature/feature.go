package feature

import (
	"context"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
	"github.com/spf13/cobra"
)

type Section int

const (
	Lifecycle Section = iota
	Developing
)

var sectionTitles = [...]string{
	Lifecycle:  "lifecycle",
	Developing: "developing",
}

func (s Section) String() string {
	return sectionTitles[s]
}

type CLI struct {
	ViaDPM   bool
	Profiles []string
}

type HTTP struct {
	Hub      *stream.Hub
	Profiles []string
}

type Command struct {
	Section Section
	Rank    int
	Summary string
	New     func(CLI) *cobra.Command
}

type Screen struct {
	Name   telemetry.ScreenName
	Pages  []string
	Routes []string
}

type Feature struct {
	Commands   []Command
	Screens    []Screen
	Mount      func(*http.ServeMux, HTTP)
	Profiles   []string
	Operations []progress.Operation
	Background func(context.Context)
}

func Static(build func() *cobra.Command) func(CLI) *cobra.Command {
	return func(CLI) *cobra.Command {
		return build()
	}
}
