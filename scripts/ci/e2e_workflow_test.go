package ci_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

func e2eDecideScript(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "e2e.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]workflowJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	for _, step := range workflow.Jobs["decide"].Steps {
		if step.ID == "decide" {
			return step.Run
		}
	}
	t.Fatal("no decide step")
	return ""
}

func runE2EDecide(t *testing.T, gh, pr, labeled string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/usr/bin/env bash\n"+gh+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "output")
	cmd := exec.Command("bash", "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", e2eDecideScript(t))
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"),
		"PR="+pr, "LABELED="+labeled, "GITHUB_REPOSITORY=o/r", "GITHUB_OUTPUT="+output)
	runErr := cmd.Run()
	data, err := os.ReadFile(output)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data), runErr
}

func TestE2ERunsByChangedPath(t *testing.T) {
	for files, want := range map[string]string{
		"internal/features/lifecycle/up.go":                                 "true",
		"internal/ui/router.go":                                             "true",
		"internal/platform/splice/versions.json":                            "true",
		"internal/platform/localnetconfig/render/templates/nginx.conf.tmpl": "true",
		"e2e/dar/dar_test.go":                                               "true",
		"packaging/component.yaml.tmpl":                                     "true",
		".github/workflows/e2e.yml":                                         "true",
		"internal/ui/router_test.go\ninternal/ui/router.go":                 "true",
		"internal/ui/router_test.go":                                        "false",
		"internal/platform/registry/testdata/state.v2.golden.json":          "false",
		"internal/platform/skills/docs/dar-upload.md":                       "false",
		"docs/telemetry.md\nfrontend/src/api.ts\ninternal/cli/app_test.go":  "false",
	} {
		t.Run(files, func(t *testing.T) {
			got, err := runE2EDecide(t, "cat <<'EOF'\n"+files+"\nEOF", "1", "false")
			if err != nil {
				t.Fatal(err)
			}
			if got != "run="+want+"\n" {
				t.Errorf("got %q, want run=%s", got, want)
			}
		})
	}
}

func TestE2ERunsWithLabelOrOutsidePullRequests(t *testing.T) {
	for name, env := range map[string][2]string{"label": {"1", "true"}, "no pull request": {"", "false"}} {
		t.Run(name, func(t *testing.T) {
			got, err := runE2EDecide(t, "echo docs/telemetry.md", env[0], env[1])
			if err != nil {
				t.Fatal(err)
			}
			if got != "run=true\n" {
				t.Errorf("got %q, want run=true", got)
			}
		})
	}
}

func TestE2EDecideFailsWhenChangedFilesAreUnknown(t *testing.T) {
	got, err := runE2EDecide(t, "exit 1", "1", "false")
	if err == nil || got != "" {
		t.Errorf("got output %q and error %v, want no output and an error", got, err)
	}
}
