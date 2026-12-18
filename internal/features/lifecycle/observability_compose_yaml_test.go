package lifecycle

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/assets"
)

func TestObservabilityComposeProfiles(t *testing.T) {
	raw, err := fs.ReadFile(assets.FS, "compose/observability.yaml")
	if err != nil {
		t.Fatalf("read embedded observability.yaml: %v", err)
	}
	s := string(raw)
	promIdx := strings.Index(s, "\n  prometheus:\n")
	grafIdx := strings.Index(s, "\n  grafana:\n")
	if promIdx < 0 || grafIdx < 0 {
		t.Fatalf("could not find prometheus/grafana service blocks in compose")
	}
	if promIdx > grafIdx {
		promIdx, grafIdx = grafIdx, promIdx
	}
	promBlock := s[promIdx:grafIdx]
	grafBlock := s[grafIdx:]

	if !strings.Contains(promBlock, `"prometheus"`) {
		t.Errorf("prometheus service block missing per-component profile entry:\n%s", promBlock)
	}
	if !strings.Contains(grafBlock, `"grafana"`) {
		t.Errorf("grafana service block missing per-component profile entry:\n%s", grafBlock)
	}
	if !strings.Contains(promBlock, `"observability"`) ||
		!strings.Contains(grafBlock, `"observability"`) {
		t.Errorf("legacy `observability` umbrella profile dropped from one or both service blocks")
	}
}
