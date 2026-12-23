package localnetconfig

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const BuiltinSource = "builtin:"

type Input struct {
	YAML    []byte
	Source  string
	Dirs    []string
	Project DamlProject

	Provisioned []types.LocalNetConfigPackagePlan
}

func ReadInput(arg string) (*Input, error) {
	if _, err := os.Stat(arg); errors.Is(err, fs.ErrNotExist) && slices.Contains(Builtins(), arg) {
		data, err := BuiltinYAML(arg)
		if err != nil {
			return nil, err
		}
		return &Input{YAML: data, Source: BuiltinSource + arg, Project: CurrentProject()}, nil
	}
	data, err := os.ReadFile(arg)
	if err != nil {
		return nil, fmt.Errorf("read the LocalNet config: %w", err)
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return nil, err
	}
	return &Input{YAML: data, Source: abs, Dirs: FileDirs(arg), Project: CurrentProject()}, nil
}

func FileDirs(file string) []string {
	abs, _ := filepath.Abs(file)
	dirs := []string{filepath.Dir(abs)}
	if cwd, err := os.Getwd(); err == nil && cwd != dirs[0] {
		dirs = append(dirs, cwd)
	}
	return dirs
}

func (in *Input) Label() string {
	return cmp.Or(in.Source, "the LocalNet config")
}

func InstanceName(data []byte) string {
	f, _ := Parse(data)
	if f == nil || registry.ValidateName(f.Name) != nil {
		return ""
	}
	return f.Name
}
