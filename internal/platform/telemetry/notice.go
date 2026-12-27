package telemetry

import (
	"fmt"
	"io"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"
)

var noticeOperationalVerbs = []string{"up", "down", "restart", "status", "doctor", "remove", "clean", "snapshot", "restore"}

func MaybeNotice(w io.Writer, verb string, interactive bool) bool {
	if !interactive {
		return false
	}
	if !slices.Contains(noticeOperationalVerbs, verb) {
		return false
	}
	on, _ := Enabled()
	if !on {
		return false
	}
	c := loadConsent()
	if c.NoticeShown {
		return false
	}
	_, _ = fmt.Fprint(w, noticeText())
	c.NoticeShown = true
	_ = saveConsent(c)
	return true
}

func noticeText() string {
	if invocation.ViaDPM() {
		return noticeIntro + noticeDPMOptOut
	}
	return noticeIntro + noticeOptOut
}

const noticeIntro = `
canton-devkit sends anonymous usage counters (command name, OS, Docker
engine, exit status) to help us prioritize fixes. No file paths, no
instance/party ids, no JWTs, no error messages — just counters,
aggregated daily, plus one random token (a UUID, NOT derived from your
machine) used only to count distinct installs.

Telemetry is ON by default. Turn it off anytime`

const noticeOptOut = `:
  canton-devkit telemetry off        (or set DPM_TELEMETRY=off / DO_NOT_TRACK=1)
See exactly what's queued:
  canton-devkit telemetry preview
Get a new random token:
  canton-devkit telemetry reset-id

`

const noticeDPMOptOut = ` by setting DPM_TELEMETRY=off or
DO_NOT_TRACK=1 in your environment.

`
