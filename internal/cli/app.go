package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/telemetry"
)

const appName = "canton-devkit"

type App struct {
	out       io.Writer
	err       io.Writer
	version   string
	commit    string
	telemetry bool
	mode      InvocationMode
}

func New(out io.Writer, err io.Writer, version, commit string) *App {
	return &App{out: out, err: err, version: version, commit: commit}
}

func (a *App) versionString() string {
	if a.commit == "" {
		return a.version
	}
	return fmt.Sprintf("%s (%s)", a.version, a.commit)
}

func (a *App) WithTelemetry() *App {
	a.telemetry = true
	return a
}

func (a *App) Run(args []string) int {
	a.mode, args = detectMode(args)
	invocation.SetViaDPM(a.mode == ViaDPM)

	root := a.buildRoot()
	if a.telemetry && telemetry.IsEnabled() {
		telemetry.Install(telemetry.NewSink(telemetry.Channel()))
		if cmd, _, err := root.Find(args); err == nil {
			telemetry.MaybeNotice(a.err, cmd, interactive())
		}
	}

	root.SetArgs(args)
	cmd, err := root.ExecuteC()

	code := 0
	if err != nil {
		var ece exitcode.ExitCodeError
		if errors.As(err, &ece) {
			code = int(ece)
		} else {
			_, _ = fmt.Fprintln(a.err, err)
			code = 1
		}
	}

	if a.telemetry && telemetry.IsEnabled() {
		telemetry.RecordCommand(cmd, code == 0)
		telemetry.Persist()
	}
	return code
}

func interactive() bool {
	if v := os.Getenv("CI"); v != "" && v != "0" && v != "false" {
		return false
	}
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
