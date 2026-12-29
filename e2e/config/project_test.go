package config

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const (
	projectPackage  = "e2e-app"
	externalPackage = "e2e-external"
)

const mainDaml = `module Main where

template Note
  with
    owner : Party
    text : Text
  where
    signatory owner
`

const damlYAML = `name: %s
version: 1.0.0
source: daml
dependencies:
  - daml-prim
  - daml-stdlib
components:
  - damlc:3.5.2
`

const devkitComponent = `  - name: canton-devkit
    path: %s
`

type project struct {
	h    *harness.Harness
	name string
	dir  string
}

func newProject(h *harness.Harness, name, components string) project {
	h.Helper()
	p := project{h: h, name: name, dir: h.TempDir()}
	h.Must(os.Mkdir(filepath.Join(p.dir, "daml"), 0o755))
	p.write("daml.yaml", fmt.Sprintf(damlYAML, name)+components)
	p.write(filepath.Join("daml", "Main.daml"), mainDaml)
	h.DPM(p.dir, "install", "package")
	return p
}

func (p project) write(name, content string) string {
	p.h.Helper()
	path := filepath.Join(p.dir, name)
	p.h.Must(os.WriteFile(path, []byte(content), 0o644))
	return path
}

func (p project) dar() string {
	return filepath.Join(p.dir, ".daml", "dist", p.name+"-1.0.0.dar")
}

func (p project) packageID() string {
	p.h.Helper()
	reader, err := zip.OpenReader(p.dar())
	p.h.Must(err)
	defer func() { _ = reader.Close() }()
	pattern := regexp.MustCompile(regexp.QuoteMeta(p.name) + `-1\.0\.0-([0-9a-f]{64})\.dalf$`)
	for _, file := range reader.File {
		if match := pattern.FindStringSubmatch(file.Name); match != nil {
			return match[1]
		}
	}
	p.h.Fatalf("%s has no main package %s", p.dar(), p.name)
	return ""
}
