package telemetry

import (
	"fmt"
	"io"
)

var noticeOperationalVerbs = set("up", "down", "restart", "status", "doctor", "remove", "clean", "snapshot", "restore")

func MaybeNotice(w io.Writer, verb string, interactive bool) bool {
	if !interactive {
		return false
	}
	if _, ok := noticeOperationalVerbs[verb]; !ok {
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
	_, _ = fmt.Fprint(w, noticeText)
	c.NoticeShown = true
	_ = saveConsent(c)
	return true
}

const noticeText = `
canton-devkit sends anonymous usage counters (command name, OS, Docker
engine, exit status) to help us prioritize fixes. No file paths, no
instance/party ids, no JWTs, no error messages — just counters,
aggregated daily, plus one random token (a UUID, NOT derived from your
machine) used only to count distinct installs. Rotate it anytime with
'telemetry reset-id'.

Telemetry is ON by default. Turn it off anytime:
  canton-devkit telemetry off        (or set DPM_TELEMETRY=off / DO_NOT_TRACK=1)
See exactly what's queued:
  canton-devkit telemetry preview

`
