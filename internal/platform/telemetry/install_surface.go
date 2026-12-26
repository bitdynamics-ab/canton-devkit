package telemetry

func RecordInstallSurfaceOnce(surface string) bool {
	if surface != "apt" {
		return false
	}
	if detectCI() {
		return false
	}
	c := loadConsent()
	if c.InstallSurfaceCounted == nil {
		c.InstallSurfaceCounted = map[string]bool{}
	}
	if c.InstallSurfaceCounted[surface] {
		return false
	}
	inc("dpm/install_surface", surface)
	c.InstallSurfaceCounted[surface] = true
	_ = saveConsent(c)
	return true
}
