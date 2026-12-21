package localnetconfig

import (
	"os"
	"path/filepath"
)

const (
	PackagesFromProject = "project"
	DamlPackageEnv      = "DAML_PACKAGE"
)

type DamlProject struct {
	Dir     string
	Default bool
}

func CurrentProject() DamlProject {
	if dir := os.Getenv(DamlPackageEnv); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return DamlProject{Dir: enclosingProject(abs), Default: true}
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return DamlProject{}
	}
	return DamlProject{Dir: enclosingProject(cwd)}
}

func ProjectFor(current, saved DamlProject) DamlProject {
	if current.Default || saved.Dir == "" {
		return current
	}
	return saved
}

func (f *File) UseProject(p DamlProject) {
	wanted := f.Packages.Project || (!f.Packages.set && p.Default)
	if p.Dir == "" || !wanted {
		return
	}
	f.Packages = Packages{List: []Package{{Name: projectName(p.Dir), Project: p.Dir}}, set: true}
}

func projectName(dir string) string {
	var p damlProject
	if err := readYAMLFile(filepath.Join(dir, damlProjectFile), &p); err == nil && p.Name != "" && p.Name != "." {
		return p.Name
	}
	return filepath.Base(dir)
}

func enclosingProject(start string) string {
	pkg := ""
	for dir := filepath.Clean(start); ; dir = filepath.Dir(dir) {
		if pkg == "" && fileExists(filepath.Join(dir, damlProjectFile)) {
			pkg = dir
		}
		if fileExists(filepath.Join(dir, multiPackageFile)) {
			if pkg == "" || multiPackageIncludes(dir, pkg) {
				return dir
			}
			return pkg
		}
		if filepath.Dir(dir) == dir {
			return pkg
		}
	}
}

func multiPackageIncludes(dir, pkg string) bool {
	w := darWalk{projects: map[string]bool{}, packages: map[string]bool{}}
	return w.project(dir) == nil && w.packages[pkg]
}
