package localnetconfig

import (
	"embed"
	"fmt"
	"slices"
	"strings"
)

//go:embed builtin/*.yaml
var builtinFiles embed.FS

var builtinNames = []string{"default", "multi-sync"}

func Builtins() []string {
	return slices.Clone(builtinNames)
}

func BuiltinYAML(name string) ([]byte, error) {
	if !slices.Contains(builtinNames, name) {
		return nil, fmt.Errorf("unknown built-in topology %q (built-ins: %s)", name, strings.Join(builtinNames, ", "))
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
