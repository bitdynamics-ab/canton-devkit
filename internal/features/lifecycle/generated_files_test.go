package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordGeneratedFiles_SkipsFilesOutsideTheDataDir(t *testing.T) {
	dataDir := t.TempDir()
	inside := filepath.Join(dataDir, "containers.yaml")
	custom := filepath.Join(dataDir, "pqs.yaml")
	outside := filepath.Join(t.TempDir(), "compose.yaml")
	for _, p := range []string{inside, custom, outside} {
		if err := os.WriteFile(p, []byte("services: {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := recordGeneratedFiles(dataDir, []string{"compose.yaml", inside, custom, outside, filepath.Join(dataDir, "missing.yaml")})
	if len(got) != 2 {
		t.Fatalf("got %+v, want two files inside the data dir", got)
	}
	if got[0].Path != "containers.yaml" || got[0].Generator != "container-rename" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].Path != "pqs.yaml" || got[1].Generator != "pqs" {
		t.Errorf("second = %+v", got[1])
	}
	sum := sha256.Sum256([]byte("services: {}\n"))
	if want := "sha256:" + hex.EncodeToString(sum[:]); got[0].SHA256 != want {
		t.Errorf("sha256 = %q, want %q", got[0].SHA256, want)
	}
}
