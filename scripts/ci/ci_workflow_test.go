package ci_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	detectJob     = "changes"
	runUnlessSkip = "${{ !cancelled() && needs.changes.outputs.code != 'false' }}"
)

type workflowStep struct {
	ID              string `yaml:"id"`
	Run             string `yaml:"run"`
	ContinueOnError any    `yaml:"continue-on-error"`
}

type workflowJob struct {
	Needs           any            `yaml:"needs"`
	If              string         `yaml:"if"`
	ContinueOnError any            `yaml:"continue-on-error"`
	Steps           []workflowStep `yaml:"steps"`
}

type workflowConcurrency struct {
	Group            string `yaml:"group"`
	CancelInProgress bool   `yaml:"cancel-in-progress"`
}

type ciWorkflow struct {
	On          map[string]map[string]any `yaml:"on"`
	Concurrency workflowConcurrency       `yaml:"concurrency"`
	Jobs        map[string]workflowJob    `yaml:"jobs"`
}

func loadCIWorkflow(t *testing.T) ciWorkflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow ciWorkflow
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow
}

func TestCIStartsOnEveryPullRequest(t *testing.T) {
	filters, ok := loadCIWorkflow(t).On["pull_request"]
	if !ok {
		t.Fatal("CI does not run on pull requests")
	}
	if len(filters) != 0 {
		t.Errorf("pull_request has filters %v, which leave required checks pending", filters)
	}
}

func TestCICancelsSupersededPullRequestRuns(t *testing.T) {
	c := loadCIWorkflow(t).Concurrency
	wantGroup := "ci-${{ github.event.pull_request.number || github.run_id }}"
	if c.Group != wantGroup {
		t.Errorf("concurrency.group is %q, want %q", c.Group, wantGroup)
	}
	if !c.CancelInProgress {
		t.Error("concurrency.cancel-in-progress must be true")
	}
}

func TestCIJobsRunUnlessDetectionReportsNoCode(t *testing.T) {
	jobs := loadCIWorkflow(t).Jobs
	if len(jobs) < 2 {
		t.Fatalf("got %d jobs, want the detection job and the jobs it gates", len(jobs))
	}
	for name, job := range jobs {
		t.Run(name, func(t *testing.T) {
			if job.ContinueOnError != nil {
				t.Error("continue-on-error hides failures")
			}
			for _, step := range job.Steps {
				if step.ContinueOnError != nil {
					t.Errorf("continue-on-error hides failures in step %q", step.ID+step.Run)
				}
			}
			if name == detectJob {
				return
			}
			if job.Needs != detectJob {
				t.Errorf("needs %v, want %s", job.Needs, detectJob)
			}
			if job.If != runUnlessSkip {
				t.Errorf("if is %q, want %q", job.If, runUnlessSkip)
			}
		})
	}
}

func detectStep(t *testing.T) string {
	t.Helper()
	for _, step := range loadCIWorkflow(t).Jobs[detectJob].Steps {
		if step.ID == "detect" {
			return step.Run
		}
	}
	t.Fatal("no detect step")
	return ""
}

func runDetectStep(t *testing.T, script string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts", "ci"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "ci", "code-changed.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "output")
	cmd := exec.Command("bash", "-e", "-c", detectStep(t))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "BASE_SHA=base", "HEAD_SHA=head", "GITHUB_OUTPUT="+output)
	runErr := cmd.Run()
	data, err := os.ReadFile(output)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data), runErr
}

func TestDetectStepReportsScriptResult(t *testing.T) {
	got, err := runDetectStep(t, "#!/usr/bin/env bash\necho false\n")
	if err != nil {
		t.Fatal(err)
	}
	if got != "code=false\n" {
		t.Errorf("got %q, want code=false", got)
	}
}

func TestDetectStepReportsNothingWhenScriptFails(t *testing.T) {
	got, err := runDetectStep(t, "#!/usr/bin/env bash\necho false\nexit 1\n")
	if err == nil {
		t.Error("want the step to fail with the script")
	}
	if got != "" {
		t.Errorf("got output %q, want none", got)
	}
}
