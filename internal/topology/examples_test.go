package topology

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExamplesHaveNoErrors(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "examples", "*", "localnet.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no example topology files: %v", err)
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		r := Check(data, CheckOptions{Dirs: []string{filepath.Dir(path)}})
		if !r.Valid {
			t.Errorf("%s: %+v", path, r.Issues)
		}
	}
}
