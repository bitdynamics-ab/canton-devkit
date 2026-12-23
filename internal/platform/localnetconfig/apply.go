package localnetconfig

import (
	"cmp"
	"path/filepath"
)

type ApplyOptions struct {
	Input        *Input
	Phase        string
	ApplyRestart bool
	Recreate     bool
}

func (o ApplyOptions) Replaces() bool { return o.ApplyRestart || o.Recreate }

func RequestInput(yaml, baseDir string) *Input {
	in := &Input{YAML: []byte(yaml), Project: CurrentProject()}
	if baseDir != "" {
		in.Dirs = []string{baseDir}
	}
	if name, ok := BuiltinNamed(in.YAML); ok {
		in.Source = BuiltinSource + name
	}
	return in
}

func RelativePackagePath(yaml []byte) string {
	f, _ := Parse(yaml)
	if f == nil {
		return ""
	}
	for _, pkg := range f.Packages.List {
		if path := cmp.Or(pkg.DAR, pkg.Project); path != "" && !filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}
