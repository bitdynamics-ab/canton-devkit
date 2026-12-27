package telemetry

import "runtime"

func recordInstallOnce() {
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
	inc("dpm/install", os)
	c.InstallCounted = true
	_ = saveConsent(c)
}
