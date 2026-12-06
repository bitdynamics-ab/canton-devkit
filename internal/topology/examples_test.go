package topology

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExamplesHaveNoErrors(t *testing.T) {
	var files []string
	for _, pattern := range []string{"*", filepath.Join("topology", "*")} {
		found, err := filepath.Glob(filepath.Join("..", "..", "examples", pattern, "localnet.yaml"))
		if err != nil || len(found) == 0 {
			t.Fatalf("no example topology files in examples/%s: %v", pattern, err)
		}
		files = append(files, found...)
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
