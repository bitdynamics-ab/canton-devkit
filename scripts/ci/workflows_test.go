package ci_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

var (
	allowedGitHubRunners = map[string]bool{
		"ubuntu-24.04":  true,
		"ubuntu-latest": true,
	}
	shaPinnedActionRe  = regexp.MustCompile(`^[^@\s]+@[0-9a-f]{40}$`)
	actionTagCommentRe = regexp.MustCompile(`^\s*#\s*(?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+@v\d|v\d+\.\d+(?:\.\d+)?\s*$)`)
	usesInlineComment  = regexp.MustCompile(`^\s*-?\s*uses:\s*\S+.*#`)
	contributingDrift  = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bself-hosted\b`),
		regexp.MustCompile(`\bubuntu-(?:latest|\d+\.\d+)\b`),
		regexp.MustCompile(`\b(?:macos|windows)-(?:latest|\d+)\b`),
		regexp.MustCompile(`\bGo \d+\.\d+\b`),
		regexp.MustCompile(`\bgolangci-lint v\d+\.\d+`),
	}
)

type parsedWorkflow struct {
	Jobs map[string]struct {
		RunsOn any    `yaml:"runs-on"`
		Uses   string `yaml:"uses"`
		Steps  []struct {
			Name string `yaml:"name"`
			Uses string `yaml:"uses"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

func workflowFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := filepath.Ext(e.Name())
		if ext == ".yml" || ext == ".yaml" {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		t.Fatalf("no workflow files found in %s", dir)
	}
	return paths
}

func parseWorkflow(data []byte) (parsedWorkflow, error) {
	var wf parsedWorkflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		return parsedWorkflow{}, err
	}
	if len(wf.Jobs) == 0 {
		return parsedWorkflow{}, fmt.Errorf("workflow defines no jobs")
	}
	return wf, nil
}

func checkWorkflowRunners(data []byte) []string {
	wf, err := parseWorkflow(data)
	if err != nil {
		return []string{err.Error()}
	}
	var violations []string
	for name, job := range wf.Jobs {
		if job.Uses != "" && job.RunsOn == nil {
			continue
		}
		runner, ok := job.RunsOn.(string)
		if !ok || !allowedGitHubRunners[runner] {
			violations = append(violations, fmt.Sprintf("job %q uses disallowed runs-on %v", name, job.RunsOn))
		}
	}
	sort.Strings(violations)
	return violations
}

func checkWorkflowActionPins(data []byte) []string {
	wf, err := parseWorkflow(data)
	if err != nil {
		return []string{err.Error()}
	}
	var violations []string
	checkUses := func(where, uses string) {
		if uses == "" || strings.HasPrefix(uses, "./") {
			return
		}
		if !shaPinnedActionRe.MatchString(uses) {
			violations = append(violations, fmt.Sprintf("%s uses unpinned action %q", where, uses))
		}
	}
	for name, job := range wf.Jobs {
		checkUses(fmt.Sprintf("job %q", name), job.Uses)
		for i, step := range job.Steps {
			label := step.Name
			if label == "" {
				label = fmt.Sprintf("step %d", i)
			}
			checkUses(fmt.Sprintf("job %q %s", name, label), step.Uses)
		}
	}
	sort.Strings(violations)
	return violations
}

func checkWorkflowActionVersionComments(data []byte) []string {
	var violations []string
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if actionTagCommentRe.MatchString(line) || usesInlineComment.MatchString(line) {
			violations = append(violations, fmt.Sprintf("line %d: redundant action version comment: %s", i+1, strings.TrimSpace(line)))
		}
	}
	return violations
}

func checkContributingDoc(text string) []string {
	var violations []string
	for i, line := range strings.Split(text, "\n") {
		for _, re := range contributingDrift {
			if match := re.FindString(line); match != "" {
				violations = append(violations, fmt.Sprintf("line %d: narrates CI or tool version %q", i+1, match))
			}
		}
	}
	return violations
}

func TestWorkflowsUseGitHubHostedRunners(t *testing.T) {
	for _, path := range workflowFiles(t, filepath.Join("..", "..", ".github", "workflows")) {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range checkWorkflowRunners(data) {
				t.Error(v)
			}
		})
	}
}

func TestWorkflowsPinActionsToCommitSHA(t *testing.T) {
	for _, path := range workflowFiles(t, filepath.Join("..", "..", ".github", "workflows")) {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range checkWorkflowActionPins(data) {
				t.Error(v)
			}
		})
	}
}

func TestWorkflowsOmitActionVersionComments(t *testing.T) {
	for _, path := range workflowFiles(t, filepath.Join("..", "..", ".github", "workflows")) {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range checkWorkflowActionVersionComments(data) {
				t.Error(v)
			}
		})
	}
}

func TestContributingAvoidsCIAndVersionNarration(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "CONTRIBUTING.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range checkContributingDoc(string(data)) {
		t.Error(v)
	}
}

func TestCheckWorkflowRunnersRejectsUnrecognisedAndInvalid(t *testing.T) {
	cases := map[string]string{
		"self-hosted string": "jobs:\n  a:\n    runs-on: self-hosted\n",
		"self-hosted array":  "jobs:\n  a:\n    runs-on: [self-hosted, Linux]\n",
		"unknown runner":     "jobs:\n  a:\n    runs-on: custom-runner\n",
		"missing runs-on":    "jobs:\n  a:\n    steps: []\n",
		"invalid yaml":       "jobs: [",
		"empty jobs":         "name: empty\n",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if got := checkWorkflowRunners([]byte(input)); len(got) == 0 {
				t.Errorf("expected violation for %s, got none", name)
			}
		})
	}
}

func TestCheckWorkflowActionPinsRejectsFloatingTagsAndInvalid(t *testing.T) {
	bad := map[string]string{
		"floating tag": "jobs:\n  a:\n    runs-on: ubuntu-24.04\n    steps:\n      - uses: actions/checkout@v5\n",
		"short sha":    "jobs:\n  a:\n    runs-on: ubuntu-24.04\n    steps:\n      - uses: actions/checkout@93cb6ef\n",
		"no ref":       "jobs:\n  a:\n    runs-on: ubuntu-24.04\n    steps:\n      - uses: actions/checkout\n",
		"invalid yaml": "jobs: [",
	}
	for name, input := range bad {
		t.Run(name, func(t *testing.T) {
			if got := checkWorkflowActionPins([]byte(input)); len(got) == 0 {
				t.Errorf("expected violation for %s, got none", name)
			}
		})
	}
	good := "jobs:\n  a:\n    runs-on: ubuntu-24.04\n    steps:\n      - uses: actions/checkout@93cb6efe18208431cddfb8368fd83d5badbf9bfd\n      - uses: ./local-action\n"
	if got := checkWorkflowActionPins([]byte(good)); len(got) != 0 {
		t.Errorf("expected no violations for valid pins, got %v", got)
	}
}

func TestCheckContributingDocRejectsCIAndVersionNarration(t *testing.T) {
	bad := []string{
		"Build jobs run on `[self-hosted, Linux]`.",
		"End-to-end journeys run on `ubuntu-24.04`.",
		"- **Language:** Go 1.26",
		"- Uses golangci-lint v2.12.2",
	}
	for _, line := range bad {
		if got := checkContributingDoc(line); len(got) == 0 {
			t.Errorf("expected violation for %q, got none", line)
		}
	}
}
