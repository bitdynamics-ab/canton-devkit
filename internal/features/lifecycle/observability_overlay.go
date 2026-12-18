package lifecycle

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/assets"
)

func MaterializeObservabilityOverlay(dataDir, projectDir string, warnw io.Writer) (string, error) {
	if dataDir == "" {
		return "", fmt.Errorf("MaterializeObservabilityOverlay: empty dataDir")
	}
	root := filepath.Join(dataDir, "observability")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("create observability dir: %w", err)
	}
	if err := fs.WalkDir(assets.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		dest := filepath.Join(root, path)
		if d.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		data, err := fs.ReadFile(assets.FS, path)
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", path, err)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if filepath.ToSlash(path) == "compose/observability.yaml" {
			return os.WriteFile(dest, data, 0o644)
		}
		return writePreservingEdits(dest, data, warnw)
	}); err != nil {
		return "", err
	}
	composeFile := filepath.Join(root, "compose", "observability.yaml")
	if _, err := os.Stat(composeFile); err != nil {
		return "", fmt.Errorf("observability overlay missing after extract: %w", err)
	}
	if err := rewriteObservabilityMounts(composeFile, root); err != nil {
		return "", err
	}

	if projectDir != "" {
		promSrc, err := fs.ReadFile(assets.FS, "compose/prometheus.yml")
		if err != nil {
			return "", fmt.Errorf("read embedded prometheus.yml: %w", err)
		}
		promDst := filepath.Join(projectDir, "prometheus.yml")
		if st, err := os.Stat(promDst); err == nil && st.IsDir() {
			if err := os.RemoveAll(promDst); err != nil {
				return "", fmt.Errorf("clear stale prometheus.yml directory: %w", err)
			}
		}
		if err := writePreservingEdits(promDst, promSrc, warnw); err != nil {
			return "", fmt.Errorf("write prometheus.yml to project dir: %w", err)
		}
	}

	return composeFile, nil
}

func writePreservingEdits(dest string, data []byte, warnw io.Writer) error {
	existing, rerr := os.ReadFile(dest)
	switch {
	case rerr == nil && bytes.Equal(existing, data):
		return nil
	case rerr == nil:
		if warnw != nil {
			_, _ = fmt.Fprintf(warnw,
				"preserving local edits to %s (differs from the bundled default; "+
					"delete it to restore the default on the next `localnet up`)\n",
				dest)
		}
		return nil
	default:
		return os.WriteFile(dest, data, 0o644)
	}
}

func rewriteObservabilityMounts(composeFile, root string) error {
	body, err := os.ReadFile(composeFile)
	if err != nil {
		return fmt.Errorf("read observability overlay: %w", err)
	}
	s := string(body)
	replacements := map[string]string{
		"./prometheus.yml":        filepath.Join(root, "compose", "prometheus.yml"),
		"../grafana/provisioning": filepath.Join(root, "grafana", "provisioning"),
		"../grafana/dashboards":   filepath.Join(root, "grafana", "dashboards"),
	}
	for from, to := range replacements {
		s = strings.ReplaceAll(s, from, filepath.ToSlash(to))
	}
	if string(body) == s {
		return nil
	}
	if err := os.WriteFile(composeFile, []byte(s), 0o644); err != nil {
		return fmt.Errorf("rewrite observability overlay mounts: %w", err)
	}
	return nil
}

const ObservabilityProfileName = "observability"

const PrometheusProfileName = "prometheus"

const GrafanaProfileName = "grafana"

func KnownProfiles() []string {
	return []string{
		ObservabilityProfileName,
		PrometheusProfileName,
		GrafanaProfileName,
		TokensV2ProfileName,
	}
}

func ValidateProfiles(profiles []string) error {
	known := make(map[string]bool, len(KnownProfiles()))
	for _, p := range KnownProfiles() {
		known[p] = true
	}
	for _, p := range profiles {
		if !known[p] {
			return fmt.Errorf("unknown profile %q — supported profiles: %s",
				p, strings.Join(KnownProfiles(), ", "))
		}
	}
	return nil
}

func ExpandObservabilityProfiles(profiles []string) (prometheus, grafana bool) {
	for _, p := range profiles {
		switch p {
		case ObservabilityProfileName:
			prometheus = true
			grafana = true
		case PrometheusProfileName:
			prometheus = true
		case GrafanaProfileName:
			grafana = true
		}
	}
	return
}
