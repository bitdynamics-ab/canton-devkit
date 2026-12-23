package dar

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/spf13/cobra"
)

func buildingCommands() map[string]func() *cobra.Command {
	return map[string]func() *cobra.Command{
		"build-upload": func() *cobra.Command { return buildBuildUpload(false) },
		"watch":        buildWatch,
	}
}

func runDAR(cmd *cobra.Command, args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err
}

func exitCode(err error) int {
	var exit exitcode.ExitCodeError
	if errors.As(err, &exit) {
		return int(exit)
	}
	return -1
}

func damlProjectWithTool(t *testing.T, name, body string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	bin := t.TempDir()
	if name != "" {
		if _, err := exec.LookPath("/bin/sh"); err != nil {
			t.Skip("/bin/sh not available")
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "daml.yaml"), []byte("name: app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return project
}

func TestBuildingCommandsExplainAMissingBuilder(t *testing.T) {
	texts := map[string]string{
		"auto": "neither `dpm` nor `daml` was found on PATH — install the Daml/DPM toolchain or pass --build-only false with a pre-built DAR\n",
		"dpm":  "`dpm` not on PATH (was forced via --builder dpm)\n",
		"daml": "`daml` not on PATH (was forced via --builder daml)\n",
		"make": "--builder must be one of: auto, dpm, daml (got \"make\")\n",
	}
	for name, command := range buildingCommands() {
		for builder, want := range texts {
			t.Run(name+"/"+builder, func(t *testing.T) {
				project := damlProjectWithTool(t, "", "")
				stdout, stderr, err := runDAR(command(), "--project", project, "--builder", builder)
				if exitCode(err) != 1 || stdout != "" || stderr != want {
					t.Errorf("exit %d, stdout %q, stderr %q", exitCode(err), stdout, stderr)
				}
			})
		}
	}
}

func TestBuildUploadRunsTheBuilderWithoutTheResolutionFileOfDPM(t *testing.T) {
	project := damlProjectWithTool(t, "daml", `/bin/mkdir -p .daml/dist && echo "$@ [$DPM_RESOLUTION_FILE] [$CDK_BUILDENV_SENTINEL]" > .daml/dist/app.dar`)
	t.Setenv("DPM_RESOLUTION_FILE", "/tmp/should-not-leak.yaml")
	t.Setenv("CDK_BUILDENV_SENTINEL", "keep-me")
	stdout, stderr, err := runDAR(buildBuildUpload(false), "--project", project, "--build-only")
	dar := filepath.Join(project, ".daml", "dist", "app.dar")
	if err != nil || !strings.HasSuffix(stdout, "Built: "+dar+"\n") {
		t.Fatalf("%v: %q %q", err, stdout, stderr)
	}
	if got, _ := os.ReadFile(dar); string(got) != "build [] [keep-me]\n" {
		t.Errorf("builder saw %q", got)
	}
}

func TestWatchRunsTheBuilderWithoutTheResolutionFileOfDPM(t *testing.T) {
	project := damlProjectWithTool(t, "daml", `/bin/mkdir -p .daml/dist && echo "$@ [$DPM_RESOLUTION_FILE] [$CDK_BUILDENV_SENTINEL]" > .daml/dist/app.dar`)
	t.Setenv("DPM_RESOLUTION_FILE", "/tmp/should-not-leak.yaml")
	t.Setenv("CDK_BUILDENV_SENTINEL", "keep-me")
	var stderr bytes.Buffer
	dar, err := runBuildCtx(t.Context(), "daml", project, &stderr)
	if err != nil {
		t.Fatalf("%v: %q", err, stderr.String())
	}
	if got, _ := os.ReadFile(dar); string(got) != "build [] [keep-me]\n" {
		t.Errorf("builder saw %q", got)
	}
}

func TestBuildUploadShowsTheWholeOutputOfAFailedBuild(t *testing.T) {
	project := damlProjectWithTool(t, "dpm", `i=0; while [ $i -lt 40 ]; do echo "error $i" >&2; i=$((i+1)); done; exit 1`)
	stdout, stderr, err := runDAR(buildBuildUpload(false), "--project", project)
	if exitCode(err) != 1 || !strings.HasPrefix(stderr, "error 0\nerror 1\n") ||
		!strings.HasSuffix(stderr, "error 39\ndar build-upload: build failed: exit status 1\n") {
		t.Errorf("exit %d, stdout %q, stderr %q", exitCode(err), stdout, stderr)
	}
}
