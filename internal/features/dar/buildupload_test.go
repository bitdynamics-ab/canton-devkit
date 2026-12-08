package dar

import (
	"strings"
	"testing"
)

func TestBuildEnv(t *testing.T) {
	t.Setenv("DPM_RESOLUTION_FILE", "/tmp/should-not-leak.yaml")
	t.Setenv("CDK_BUILDENV_SENTINEL", "keep-me")

	env := buildEnv()

	var sawSentinel bool
	for _, kv := range env {
		if strings.HasPrefix(kv, "DPM_RESOLUTION_FILE=") {
			t.Errorf("buildEnv() leaked DPM_RESOLUTION_FILE into the child env: %q", kv)
		}
		if kv == "CDK_BUILDENV_SENTINEL=keep-me" {
			sawSentinel = true
		}
	}
	if !sawSentinel {
		t.Error("buildEnv() dropped an unrelated env var (CDK_BUILDENV_SENTINEL) — it should only strip DPM_RESOLUTION_FILE")
	}
}
