package skills

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The docs live in ./docs/*.md, co-located with this file so the
// //go:embed directive stays inside the package directory (Go
// forbids `..` in embed patterns).
//
//go:embed docs/*.md
var docsFS embed.FS

type Skill struct {
	Filename    string `json:"filename"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
}

func List() ([]Skill, error) {
	entries, err := fs.ReadDir(docsFS, "docs")
	if err != nil {
		return nil, fmt.Errorf("read embedded skills: %w", err)
	}
	out := make([]Skill, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		b, err := docsFS.ReadFile("docs/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Name(), err)
		}
		name, desc := parseFrontmatter(string(b))
		out = append(out, Skill{
			Filename:    e.Name(),
			Name:        name,
			Description: desc,
			Body:        string(b),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Filename < out[j].Filename })
	return out, nil
}

func parseFrontmatter(body string) (name, description string) {
	lines := strings.Split(body, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", ""
	}
	for _, ln := range lines[1:] {
		t := strings.TrimSpace(ln)
		if t == "---" {
			break
		}
		if v, ok := strings.CutPrefix(t, "name:"); ok {
			name = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(t, "description:"); ok {
			description = strings.TrimSpace(v)
		}
	}
	return name, description
}

type Target string

const (
	TargetClaude Target = "claude"
	TargetCodex  Target = "codex"
)

func TargetDir(t Target, override string) (string, error) {
	if override != "" {
		return override, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	switch t {
	case TargetClaude:
		return filepath.Join(home, ".claude", "skills"), nil
	case TargetCodex:
		return filepath.Join(home, ".codex", "skills"), nil
	default:
		return "", fmt.Errorf("unknown skills target %q (use claude or codex)", t)
	}
}

type InstallResult struct {
	Written []string `json:"written"`
	Skipped []string `json:"skipped,omitempty"`
}

func Install(dir string, force bool) (InstallResult, error) {
	var res InstallResult
	if dir == "" {
		return res, fmt.Errorf("install dir is empty")
	}
	all, err := List()
	if err != nil {
		return res, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, fmt.Errorf("create skills dir: %w", err)
	}
	for _, s := range all {
		skillDir := filepath.Join(dir, strings.TrimSuffix(s.Filename, ".md"))
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			return res, fmt.Errorf("create %s: %w", skillDir, err)
		}
		dest := filepath.Join(skillDir, "SKILL.md")
		if !force {
			if existing, rerr := os.ReadFile(dest); rerr == nil && string(existing) != s.Body {
				res.Skipped = append(res.Skipped, dest)
				continue
			}
		}
		if err := os.WriteFile(dest, []byte(s.Body), 0o644); err != nil {
			return res, fmt.Errorf("write %s: %w", dest, err)
		}
		res.Written = append(res.Written, dest)
	}
	return res, nil
}
