package dar

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const packageName = "e2e-notes"

const damlYAML = `name: ` + packageName + `
version: %s
source: daml
dependencies:
  - daml-prim
  - daml-stdlib
components:
  - damlc:3.5.2
`

const mainV1 = `module Main where

template Note
  with
    owner : Party
    text : Text
  where
    signatory owner
`

const mainV2 = `module Main where

template Note
  with
    owner : Party
    text : Text
    tag : Optional Text
  where
    signatory owner

    choice Retag : ContractId Note
      with
        newTag : Text
      controller owner
      do create this with tag = Some newTag
`

type project struct {
	h   *harness.Harness
	dir string
}

type archive struct {
	path string
	id   string
}

func newProject(h *harness.Harness) project {
	h.Helper()
	p := project{h: h, dir: h.TempDir()}
	h.Must(os.Mkdir(filepath.Join(p.dir, "daml"), 0o755))
	p.setVersion("1.0.0")
	p.setSource(mainV1)
	h.DPM(p.dir, "install", "package")
	return p
}

func (p project) setVersion(version string) {
	p.h.Helper()
	p.h.Must(os.WriteFile(filepath.Join(p.dir, "daml.yaml"), fmt.Appendf(nil, damlYAML, version), 0o644))
}

func (p project) setSource(daml string) {
	p.h.Helper()
	p.h.Must(os.WriteFile(filepath.Join(p.dir, "daml", "Main.daml"), []byte(daml), 0o644))
}

func (p project) archive(version string) archive {
	p.h.Helper()
	path := filepath.Join(p.dir, ".daml", "dist", packageName+"-"+version+".dar")
	id, err := mainPackageID(path, version)
	p.h.Must(err)
	return archive{path: path, id: id}
}

func mainPackageID(path, version string) (string, error) {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = reader.Close() }()
	pattern := regexp.MustCompile(regexp.QuoteMeta(packageName+"-"+version) + `-([0-9a-f]{64})\.dalf$`)
	for _, file := range reader.File {
		if match := pattern.FindStringSubmatch(file.Name); match != nil {
			return match[1], nil
		}
	}
	return "", fmt.Errorf("%s has no main package %s %s", path, packageName, version)
}
