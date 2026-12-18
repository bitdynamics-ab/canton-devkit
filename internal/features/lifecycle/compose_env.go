package lifecycle

import (
	"fmt"
	"os"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type ComposeEnv struct {
	EnvFiles []string
	Env      []string
}

func ComposeEnvForInstance(state *registry.State, uiPortOverrides map[string]int) (ComposeEnv, error) {
	if state == nil {
		return ComposeEnv{}, fmt.Errorf("ComposeEnvForInstance: nil state")
	}

	files, err := composeEnvFiles(state)
	if err != nil {
		return ComposeEnv{}, err
	}

	if len(uiPortOverrides) > 0 {
		overrideMap := make(map[string]string, len(uiPortOverrides))
		for k, v := range uiPortOverrides {
			overrideMap[k] = fmt.Sprintf("%d", v)
		}
		tmp, err := writeOverrideEnv(state.DataDir, overrideMap)
		if err != nil {
			return ComposeEnv{}, fmt.Errorf("write port overrides: %w", err)
		}
		files = append(files, tmp)
	}

	return ComposeEnv{
		EnvFiles: files,
		Env:      nil,
	}, nil
}

func writeOverrideEnv(dataDir string, vars map[string]string) (string, error) {
	path := fmt.Sprintf("%s/override.env", dataDir)
	var b []byte
	for k, v := range vars {
		b = append(b, []byte(k+"="+v+"\n")...)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
