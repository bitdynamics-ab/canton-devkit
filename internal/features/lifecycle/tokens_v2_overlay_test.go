package lifecycle

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaterializeTokensV2Overlay_WritesExpectedFile(t *testing.T) {
	dataDir := t.TempDir()
	out, err := MaterializeTokensV2Overlay(dataDir, nil)
	if err != nil {
		t.Fatalf("MaterializeTokensV2Overlay: %v", err)
	}

	wantDir := filepath.Join(dataDir, "tokens-v2")
	if !strings.HasPrefix(out, wantDir+string(filepath.Separator)) {
		t.Errorf("overlay path %q is not under %q", out, wantDir)
	}

	body, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read overlay: %v", err)
	}
	want := []string{
		"alpha-version-support=true",
		"non-standard-config=true",
		"initial-protocol-version=35",
		"ADDITIONAL_CONFIG_TOKEN_STANDARD_V2_DEVNET",
	}
	for _, s := range want {
		if !strings.Contains(string(body), s) {
			t.Errorf("overlay missing %q; got:\n%s", s, body)
		}
	}
}

func TestMaterializeTokensV2Overlay_Idempotent(t *testing.T) {
	dataDir := t.TempDir()
	first, err := MaterializeTokensV2Overlay(dataDir, nil)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	second, err := MaterializeTokensV2Overlay(dataDir, nil)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if first != second {
		t.Errorf("idempotent run returned different paths: %q vs %q", first, second)
	}
}

func TestMaterializeTokensV2Overlay_NoOpWhenBytesMatch(t *testing.T) {
	dataDir := t.TempDir()
	out, err := MaterializeTokensV2Overlay(dataDir, nil)
	if err != nil {
		t.Fatalf("first materialise: %v", err)
	}
	stat1, err := os.Stat(out)
	if err != nil {
		t.Fatalf("stat after first: %v", err)
	}
	old := stat1.ModTime().Add(-1 * 60 * 60 * 1_000_000_000)
	if err := os.Chtimes(out, old, old); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	if _, err := MaterializeTokensV2Overlay(dataDir, nil); err != nil {
		t.Fatalf("second materialise: %v", err)
	}
	stat2, err := os.Stat(out)
	if err != nil {
		t.Fatalf("stat after second: %v", err)
	}
	if !stat2.ModTime().Equal(old) {
		t.Errorf("expected mtime unchanged (no write); got %v vs backdated %v",
			stat2.ModTime(), old)
	}
}

func TestMaterializeTokensV2Overlay_PreservesOperatorEdits(t *testing.T) {
	dataDir := t.TempDir()
	out, err := MaterializeTokensV2Overlay(dataDir, nil)
	if err != nil {
		t.Fatalf("first materialise: %v", err)
	}

	edited := []byte("# operator tweak: point at a custom snapshot\n")
	if err := os.WriteFile(out, edited, 0o644); err != nil {
		t.Fatalf("simulate operator edit: %v", err)
	}

	var warn bytes.Buffer
	if _, err := MaterializeTokensV2Overlay(dataDir, &warn); err != nil {
		t.Fatalf("re-materialise over edited overlay: %v", err)
	}

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read after re-materialise: %v", err)
	}
	if !bytes.Equal(got, edited) {
		t.Errorf("operator edit was clobbered:\n got: %q\nwant: %q", got, edited)
	}
	if !strings.Contains(warn.String(), out) {
		t.Errorf("expected a drift notice mentioning %q on the warn writer, got %q", out, warn.String())
	}
}

func TestMaterializeTokensV2Overlay_RejectsEmptyDataDir(t *testing.T) {
	_, err := MaterializeTokensV2Overlay("", nil)
	if err == nil {
		t.Fatal("expected error for empty dataDir, got nil")
	}
	if !strings.Contains(err.Error(), "empty dataDir") {
		t.Errorf("error %q should mention empty dataDir", err.Error())
	}
}
