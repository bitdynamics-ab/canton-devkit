package telemetry

import (
	"runtime"
	"testing"
)

func TestRecordInstallOnce_FiresOncePerMachine(t *testing.T) {
	sandbox(t)
	t.Setenv("CI", "")
	Install(NewSink("dev"))

	for i := 0; i < 5; i++ {
		recordInstallOnce()
	}
	Persist()

	agg, err := PreviewCurrentPeriod()
	if err != nil {
		t.Fatal(err)
	}
	osB := normOS(runtime.GOOS)
	if got := agg.Counters["dpm/install"][osB]; got != 1 {
		t.Errorf("dpm/install[%s] = %d, want 1 (must fire once per machine)", osB, got)
	}
	if !loadConsent().InstallCounted {
		t.Error("InstallCounted flag was not persisted")
	}
}

func TestRecordInstallOnce_SkipsCI(t *testing.T) {
	sandbox(t)
	t.Setenv("CI", "true")
	Install(NewSink("dev"))

	recordInstallOnce()
	Persist()

	agg, _ := PreviewCurrentPeriod()
	if _, ok := agg.Counters["dpm/install"]; ok {
		t.Error("dpm/install was recorded under CI — must be gated to non-CI")
	}
	if loadConsent().InstallCounted {
		t.Error("InstallCounted should stay false under CI (ephemeral host)")
	}
}
