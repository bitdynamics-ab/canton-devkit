package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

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

	if a.telemetry && telemetry.IsEnabled() {
		telemetry.Install(telemetry.NewSink(telemetry.Channel()))
		telemetry.MaybeNotice(a.err, firstVerb(args), interactive())
	}

	root := a.buildRoot()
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
		verb := localnetVerb(cmd)
		if verb != "" {
			telemetry.Inc("dpm/command", verb)
			outcome := "ok"
			if code != 0 {
				outcome = "fail"
			}
			telemetry.Inc("dpm/command_exit", verb+"/"+outcome)
			if verb == "token" {
				if act := tokenAction(cmd); act != "" {
					telemetry.Inc("dpm/token_action", act)
				}
			}
			telemetry.RecordContext()
			telemetry.RecordInstallOnce()
		}
		telemetry.Persist()
	}
	return code
}

func localnetVerb(cmd interface{ CommandPath() string }) string {
	if cmd == nil {
		return ""
	}
	parts := strings.Fields(cmd.CommandPath())
	for i, p := range parts {
		if p == "localnet" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

func tokenAction(cmd interface{ CommandPath() string }) string {
	if cmd == nil {
		return ""
	}
	parts := strings.Fields(cmd.CommandPath())
	for i, p := range parts {
		if p == "token" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

func firstVerb(args []string) string {
	seenLocalnet := false
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if !seenLocalnet {
			if a == "localnet" {
				seenLocalnet = true
			}
			continue
		}
		return a
	}
	return ""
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
