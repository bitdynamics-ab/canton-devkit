package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const (
	envDoNotTrack = "DO_NOT_TRACK"
	envToggle     = "DPM_TELEMETRY"
	envDebug      = "DPM_TELEMETRY_DEBUG"
)

func consentPath() string { return filepath.Join(telemetryDir(), "config.json") }

type consent struct {
	SchemaVersion         int             `json:"schema_version"`
	Enabled               *bool           `json:"enabled,omitempty"`
	NoticeShown           bool            `json:"notice_shown"`
	InstallCounted        bool            `json:"install_counted,omitempty"`
	InstallSurfaceCounted map[string]bool `json:"install_surface_counted,omitempty"`
	InstallID             string          `json:"install_id,omitempty"`
	UpdatedAt             string          `json:"updated_at,omitempty"`
}

func loadConsent() consent {
	b, err := os.ReadFile(consentPath())
	if err != nil {
		return consent{SchemaVersion: SchemaVersion}
	}
	var c consent
	if json.Unmarshal(b, &c) != nil {
		return consent{SchemaVersion: SchemaVersion}
	}
	return c
}

func saveConsent(c consent) error {
	c.SchemaVersion = SchemaVersion
	c.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := os.MkdirAll(telemetryDir(), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(consentPath(), b, 0o644)
}

type Source string

const (
	SourceDoNotTrack Source = "DO_NOT_TRACK env"
	SourceEnvToggle  Source = "DPM_TELEMETRY env"
	SourceConfig     Source = "config file"
	SourceDefault    Source = "default (opt-out)"
)

func Enabled() (bool, Source) {
	if v := os.Getenv(envDoNotTrack); v != "" && v != "0" {
		return false, SourceDoNotTrack
	}
	switch os.Getenv(envToggle) {
	case "on", "1", "true":
		return true, SourceEnvToggle
	case "off", "0", "false":
		return false, SourceEnvToggle
	}
	if c := loadConsent(); c.Enabled != nil {
		return *c.Enabled, SourceConfig
	}
	return true, SourceDefault
}

func IsEnabled() bool { on, _ := Enabled(); return on }

func SetEnabled(on bool) error {
	c := loadConsent()
	c.Enabled = &on
	c.NoticeShown = true
	if !on {
		c.InstallID = ""
	}
	return saveConsent(c)
}

func debugEnabled() bool { return os.Getenv(envDebug) == "1" }
