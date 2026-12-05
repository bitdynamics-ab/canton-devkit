package topology

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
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

func projectDAR(dir string) (types.TopologyDAR, error) {
	var p damlProject
	if err := readYAMLFile(filepath.Join(dir, damlProjectFile), &p); err != nil {
		return types.TopologyDAR{}, err
	}
	if p.Name == "" || p.Name == "." {
		p.Name = filepath.Base(dir)
	}
	path := filepath.Join(dir, ".daml", "dist", p.Name+"-"+p.Version+".dar")
	return types.TopologyDAR{Name: p.Name, Version: p.Version, Path: path, Exists: fileExists(path)}, nil
}

func DiscoverDARs(dir string) ([]types.TopologyDAR, error) {
	if fileExists(filepath.Join(dir, damlProjectFile)) {
		dar, err := projectDAR(dir)
		if err != nil {
			return nil, err
		}
		return []types.TopologyDAR{dar}, nil
	}
	var m multiPackage
	if err := readYAMLFile(filepath.Join(dir, multiPackageFile), &m); err != nil {
		return nil, err
	}
	dars := make([]types.TopologyDAR, 0, len(m.Packages))
	for _, pkg := range m.Packages {
		pkgDir := filepath.Join(dir, pkg)
		if !fileExists(filepath.Join(pkgDir, damlProjectFile)) {
			return nil, fmt.Errorf("%s lists %s, which has no %s", filepath.Join(dir, multiPackageFile), pkg, damlProjectFile)
		}
		dar, err := projectDAR(pkgDir)
		if err != nil {
			return nil, err
		}
		dars = append(dars, dar)
	}
	return dars, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
