package telemetry

import (
	"crypto/rand"
	"encoding/hex"
)

func installID() string {
	if detectCI() {
		return ""
	}
	c := loadConsent()
	if c.InstallID != "" {
		return c.InstallID
	}
	id := newInstallID()
	if id == "" {
		return ""
	}
	c.InstallID = id
	_ = saveConsent(c)
	return id
}

func newInstallID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func ResetInstallID() error {
	c := loadConsent()
	c.InstallID = ""
	return saveConsent(c)
}
