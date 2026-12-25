package dpm

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const projectName = "e2e-dpm-dar"

const mainDaml = `module Main where

import Daml.Script

setup : Script ()
setup = pure ()
`

const damlYAML = `name: ` + projectName + `
source: daml
init-script: Main:setup
version: 0.0.1
dependencies:
  - daml-prim
  - daml-stdlib
  - daml-script
components:
  - damlc:3.5.2
  - daml-script:3.5.2
  - name: canton-devkit
    path: %s
`

func TestDPMProject(t *testing.T) {
	h := harness.New(t, "dpm-project")
	project := h.TempDir()
	h.Must(os.Mkdir(filepath.Join(project, "daml"), 0o755))
	h.Must(os.WriteFile(filepath.Join(project, "daml", "Main.daml"), []byte(mainDaml), 0o644))
	h.Must(os.WriteFile(filepath.Join(project, "daml.yaml"), fmt.Appendf(nil, damlYAML, h.DPMComponent()), 0o644))

	h.Step("dpm installs DevKit as a component", func() {
		h.DPM(project, "install", "package")
	})

	h.Step("dpm localnet runs this binary", func() {
		args := []string{"localnet", "versions", "--offline", "--format", "json"}
		viaDPM, direct := h.DPM(project, args...), h.CLI(args...)
		if viaDPM.Stdout != direct.Stdout {
			h.Fatalf("dpm localnet printed\n%s\nthe binary printed\n%s", viaDPM.Stdout, direct.Stdout)
		}
		viaDPM.Verified("prints the same through dpm as directly")
		help := h.DPM(project, "localnet", "dar", "build-upload", "--help").Stdout
		if !strings.Contains(help, "--build-only") || strings.Contains(help, "--project") {
			h.Fatalf("help must hide --project, which dpm does not support:\n%s", help)
		}
	})

	h.Step("DevKit builds a DAR with the dpm that started it", func() {
		h.DPM(project, "localnet", "dar", "build-upload", "--build-only")
		dars, err := filepath.Glob(filepath.Join(project, ".daml", "dist", "*.dar"))
		h.Must(err)
		if len(dars) != 1 {
			h.Fatalf("built %v, want one DAR", dars)
		}
		h.Must(containsPackage(dars[0], projectName))
	})
}

func containsPackage(dar, name string) error {
	archive, err := zip.OpenReader(dar)
	if err != nil {
		return err
	}
	defer func() { _ = archive.Close() }()
	for _, file := range archive.File {
		if base := filepath.Base(file.Name); strings.HasPrefix(base, name) && strings.HasSuffix(base, ".dalf") {
			return nil
		}
	}
	return fmt.Errorf("%s has no compiled package named %s", dar, name)
}
