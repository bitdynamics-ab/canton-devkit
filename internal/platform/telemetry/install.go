package telemetry

import "runtime"

func RecordInstallOnce() {
	c := loadConsent()
	if c.InstallCounted {
		return
	}
	if detectCI() {
		return
	}
	os := normOS(runtime.GOOS)
	if os == "" {
		return
	}
	Inc("dpm/install", os)
	c.InstallCounted = true
	_ = saveConsent(c)
}
