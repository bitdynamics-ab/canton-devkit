package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var generatorForFile = map[string]string{
	"containers.yaml":     "container-rename",
	"loopback-ports.yaml": "loopback-ports",
	"nginx-vhosts.yaml":   "nginx-vhosts",
	"overlay.env":         "overlay-env",
}

func recordGeneratedFiles(dataDir string, paths []string) []registry.GeneratedFile {
	var out []registry.GeneratedFile
	for _, p := range paths {
		rel, err := filepath.Rel(dataDir, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		generator, ok := generatorForFile[filepath.Base(p)]
		if !ok {
			generator = strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		}
		out = append(out, registry.GeneratedFile{
			Path:      filepath.ToSlash(rel),
			SHA256:    "sha256:" + hex.EncodeToString(sum[:]),
			Generator: generator,
		})
	}
	return out
}
