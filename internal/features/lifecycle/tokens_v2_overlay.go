package lifecycle

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/assets"
)

const TokensV2ProfileName = "tokens-v2"

func MaterializeTokensV2Overlay(dataDir string, warnw io.Writer) (string, error) {
	if dataDir == "" {
		return "", fmt.Errorf("MaterializeTokensV2Overlay: empty dataDir")
	}
	root := filepath.Join(dataDir, "tokens-v2")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("create tokens-v2 dir: %w", err)
	}

	const embedPath = "compose/tokens-v2.yml"
	data, err := fs.ReadFile(assets.FS, embedPath)
	if err != nil {
		return "", fmt.Errorf("read embedded %s: %w", embedPath, err)
	}
	dest := filepath.Join(root, "tokens-v2.yml")
	if err := writePreservingEdits(dest, data, warnw); err != nil {
		return "", fmt.Errorf("write tokens-v2 overlay: %w", err)
	}
	return dest, nil
}
