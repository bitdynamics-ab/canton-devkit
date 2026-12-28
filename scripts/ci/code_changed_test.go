package ci_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-c", "user.name=test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, path string) {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("content of "+path+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir string) string {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "change")
	return git(t, dir, "rev-parse", "HEAD")
}

func codeChanged(t *testing.T, dir, base, head string) string {
	t.Helper()
	script, err := filepath.Abs("code-changed.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script, base, head)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("code-changed.sh: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func TestCodeChangedByPath(t *testing.T) {
	for path, want := range map[string]string{
		"main.go":                            "true",
		"telemetry-collector/deep/x.go":      "true",
		"go.mod":                             "true",
		".github/workflows/release.yml":      "true",
		".golangci.boundaries.yml":           "true",
		"frontend/src/api.ts":                "true",
		"internal/platform/skills/docs/a.md": "true",
		"schema/localnet.v1.schema.json":     "true",
		"docs/design/mockups/a.jsx":          "true",
		"CONTRIBUTING.md":                    "true",
		"skills/README.md":                   "true",
		"new-folder/data.json":               "true",
		"docs/design/mockups/notes.md":       "false",
		"docs/faq.md":                        "false",
		"website/src/content/docs/faq.md":    "false",
		"README.md":                          "false",
		".pi/skills/verify/scripts/run.sh":   "false",
	} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			git(t, dir, "init", "-q")
			base := commit(t, dir)
			write(t, dir, path)
			if got := codeChanged(t, dir, base, commit(t, dir)); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

func TestCodeChangedIgnoresCommitsOnlyOnBase(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	fork := commit(t, dir)
	write(t, dir, "main.go")
	base := commit(t, dir)
	git(t, dir, "checkout", "-q", "-b", "docs", fork)
	write(t, dir, "README.md")
	if got := codeChanged(t, dir, base, commit(t, dir)); got != "false" {
		t.Errorf("got %s, want false", got)
	}
}

func TestCodeChangedSeesCodeRenamedAway(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	write(t, dir, "main.go")
	base := commit(t, dir)
	git(t, dir, "mv", "main.go", "notes.txt")
	if got := codeChanged(t, dir, base, commit(t, dir)); got != "true" {
		t.Errorf("got %s, want true", got)
	}
}

func TestCodeChangedRunsChecksWhenBaseIsUnknown(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	head := commit(t, dir)
	if got := codeChanged(t, dir, strings.Repeat("0", 40), head); got != "true" {
		t.Errorf("got %s, want true", got)
	}
}

func TestCodeChangedSeesCodeAmongDocs(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	base := commit(t, dir)
	write(t, dir, "docs/faq.md")
	write(t, dir, "main.go")
	if got := codeChanged(t, dir, base, commit(t, dir)); got != "true" {
		t.Errorf("got %s, want true", got)
	}
}

func TestCodeChangedRunsChecksOutsideARepository(t *testing.T) {
	if got := codeChanged(t, t.TempDir(), "base", "head"); got != "true" {
		t.Errorf("got %s, want true", got)
	}
}

func TestCodeChangedRejectsMissingRefs(t *testing.T) {
	out, err := exec.Command("bash", "code-changed.sh", "base").Output()
	if err == nil {
		t.Error("want an error when the head ref is missing")
	}
	if len(out) != 0 {
		t.Errorf("got output %q, want none", out)
	}
}
