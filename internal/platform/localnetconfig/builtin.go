package localnetconfig

import (
	"embed"
	"fmt"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

//go:embed builtin/*.yaml
var builtinFiles embed.FS

var builtinNames = []string{registry.TopologyProfileDefault, registry.TopologyProfileMultiSync}

func Builtins() []string {
	return slices.Clone(builtinNames)
}

func BuiltinYAML(name string) ([]byte, error) {
	if !slices.Contains(builtinNames, name) {
		return nil, fmt.Errorf("unknown built-in profile %q (built-ins: %s)", name, strings.Join(builtinNames, ", "))
	}
	return builtinFiles.ReadFile("builtin/" + name + ".yaml")
}

func Builtin(name string) (*File, error) {
	data, err := BuiltinYAML(name)
	if err != nil {
		return nil, err
	}
	f, _ := Parse(data)
	return f, nil
}
