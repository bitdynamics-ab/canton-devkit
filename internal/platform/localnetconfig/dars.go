package localnetconfig

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"go.yaml.in/yaml/v3"
)

const (
	damlProjectFile  = "daml.yaml"
	multiPackageFile = "multi-package.yaml"
)

type damlProject struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

type multiPackage struct {
	Packages []string `yaml:"packages"`
	Projects []string `yaml:"projects"`
}

func readYAMLFile(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(data, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func projectDAR(dir string) (types.LocalNetConfigDAR, error) {
	var p damlProject
	if err := readYAMLFile(filepath.Join(dir, damlProjectFile), &p); err != nil {
		return types.LocalNetConfigDAR{}, err
	}
	if p.Name == "" || p.Name == "." {
		p.Name = filepath.Base(dir)
	}
	path := filepath.Join(dir, ".daml", "dist", p.Name+"-"+p.Version+".dar")
	return types.LocalNetConfigDAR{Name: p.Name, Version: p.Version, Path: path, Exists: fileExists(path)}, nil
}

func DiscoverDARs(dir string) ([]types.LocalNetConfigDAR, error) {
	dir = filepath.Clean(dir)
	if fileExists(filepath.Join(dir, damlProjectFile)) {
		dar, err := projectDAR(dir)
		if err != nil {
			return nil, err
		}
		return []types.LocalNetConfigDAR{dar}, nil
	}
	if !fileExists(filepath.Join(dir, multiPackageFile)) {
		return nil, fmt.Errorf("%s has no %s or %s", dir, damlProjectFile, multiPackageFile)
	}
	w := darWalk{projects: map[string]bool{}, packages: map[string]bool{}, dars: []types.LocalNetConfigDAR{}}
	if err := w.project(dir); err != nil {
		return nil, err
	}
	return w.dars, nil
}

type darWalk struct {
	projects map[string]bool
	packages map[string]bool
	dars     []types.LocalNetConfigDAR
}

func (w *darWalk) project(dir string) error {
	if w.projects[dir] {
		return nil
	}
	w.projects[dir] = true
	manifest := filepath.Join(dir, multiPackageFile)
	var m multiPackage
	if err := readYAMLFile(manifest, &m); err != nil {
		return err
	}
	for _, ref := range m.Packages {
		pkgDir := resolveFrom(dir, ref)
		if w.packages[pkgDir] {
			continue
		}
		w.packages[pkgDir] = true
		if !fileExists(filepath.Join(pkgDir, damlProjectFile)) {
			return fmt.Errorf("%s lists %s, which has no %s%s", manifest, ref, damlProjectFile, listedUnder(pkgDir, multiPackageFile, "projects"))
		}
		dar, err := projectDAR(pkgDir)
		if err != nil {
			return err
		}
		w.dars = append(w.dars, dar)
	}
	for _, ref := range m.Projects {
		projectDir := resolveFrom(dir, ref)
		if !fileExists(filepath.Join(projectDir, multiPackageFile)) {
			return fmt.Errorf("%s lists project %s, which has no %s%s", manifest, ref, multiPackageFile, listedUnder(projectDir, damlProjectFile, "packages"))
		}
		if err := w.project(projectDir); err != nil {
			return err
		}
	}
	return nil
}

func resolveFrom(dir, ref string) string {
	if filepath.IsAbs(ref) {
		return filepath.Clean(ref)
	}
	return filepath.Join(dir, ref)
}

func listedUnder(dir, file, key string) string {
	if fileExists(filepath.Join(dir, file)) {
		return fmt.Sprintf("; it has a %s, so list it under %s", file, key)
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
