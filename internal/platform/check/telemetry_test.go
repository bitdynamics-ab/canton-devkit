package check

import "testing"

func TestTelemetryID_DropsNames(t *testing.T) {
	for id, want := range map[string]string{
		"host.docker":                          "host.docker",
		"participant.trader-1.synchronizers":   "participant.synchronizers",
		"validator.alpha.readyz":               "validator.readyz",
		"ui.app_provider_ui":                   "ui.app_provider_ui",
		"declared.user.alpha.ops@example.com":  "declared.user",
		"declared.vetting.assets.alpha.global": "declared.vetting",
	} {
		if got := telemetryID(id); got != want {
			t.Errorf("telemetryID(%q) = %q, want %q", id, got, want)
		}
	}
}
