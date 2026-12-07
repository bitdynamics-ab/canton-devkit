package telemetry

func RecordInstallSurfaceOnce(surface string) bool {
	if !allowed("dpm/install_surface", surface) {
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
	Inc("dpm/install_surface", surface)
	c.InstallSurfaceCounted[surface] = true
	_ = saveConsent(c)
	return true
}
