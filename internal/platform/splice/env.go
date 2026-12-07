package splice

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// We load them ourselves (rather than passing each as `--env-file`) because
// docker compose's `--env-file` does NOT perform `${VAR}` interpolation
// across files, but the Splice env files heavily cross-reference each other
// (e.g. postgres.env: `POSTGRES_USER=${DB_USER}`).
func EnvFiles() []string {
	return []string{
		"compose.env",
		"env/common.env",
		"env/postgres.env",
		"env/splice.env",
		"env/alpha-protocol-version.env",
		"env/app-provider-auth-on.env",
		"env/app-user-auth-on.env",
		"env/sv-auth-on.env",
	}
}

var envLine = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*$`)

const maxExpandDepth = 16

func LoadEnv(projectDir string, files []string, overrides map[string]string) ([]string, error) {
	resolved := envFromOSEnv()

	for _, rel := range files {
		path := filepath.Join(projectDir, rel)
		f, err := os.Open(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("open %s: %w", path, err)
		}

		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			m := envLine.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			key, raw := m[1], stripInlineComment(m[2])
			raw = stripQuotes(strings.TrimSpace(raw))
			resolved[key] = expand(raw, resolved)
		}
		_ = f.Close()
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
	}

	for k, v := range overrides {
		resolved[k] = expand(v, resolved)
	}

	out := make([]string, 0, len(resolved))
	for k, v := range resolved {
		out = append(out, k+"="+v)
	}
	return out, nil
}

func envFromOSEnv() map[string]string {
	m := make(map[string]string, len(os.Environ()))
	for _, e := range os.Environ() {
		if i := strings.IndexByte(e, '='); i > 0 {
			m[e[:i]] = e[i+1:]
		}
	}
	return m
}

// We hand-roll the parser instead of using regexp because Go's RE2
// can't match balanced braces — and Splice env files include defaults
// that themselves contain `${VAR}`. `$$` is preserved as a literal `$`,
// matching `make`/`docker compose` substitution semantics.
func expand(s string, m map[string]string) string {
	return expandDepth(s, m, 0)
}

func expandDepth(s string, m map[string]string, depth int) string {
	if depth >= maxExpandDepth {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))

	i := 0
	for i < len(s) {
		c := s[i]
		if c != '$' || i+1 >= len(s) {
			b.WriteByte(c)
			i++
			continue
		}
		next := s[i+1]

		if next == '$' {
			b.WriteByte('$')
			i += 2
			continue
		}

		if next == '{' {
			end, ok := findMatchingBrace(s, i+1)
			if !ok {
				b.WriteByte(c)
				i++
				continue
			}
			body := s[i+2 : end]
			key, hasDef, def := splitBracedRef(body)
			if !isValidIdent(key) {
				b.WriteString(s[i : end+1])
				i = end + 1
				continue
			}
			b.WriteString(resolve(key, hasDef, def, m, depth))
			i = end + 1
			continue
		}

		if isIdentStart(next) {
			j := i + 1
			for j < len(s) && isIdentCont(s[j]) {
				j++
			}
			key := s[i+1 : j]
			b.WriteString(resolve(key, false, "", m, depth))
			i = j
			continue
		}

		b.WriteByte(c)
		i++
	}
	return b.String()
}

func resolve(key string, hasDef bool, def string, m map[string]string, depth int) string {
	if v, ok := m[key]; ok && v != "" {
		return v
	}
	if hasDef {
		return expandDepth(def, m, depth+1)
	}
	return ""
}

func findMatchingBrace(s string, start int) (int, bool) {
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return -1, false
}

func splitBracedRef(body string) (key string, hasDef bool, def string) {
	if i := strings.Index(body, ":-"); i >= 0 {
		return body[:i], true, body[i+2:]
	}
	return body, false, ""
}

func isIdentStart(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_'
}

func isIdentCont(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isValidIdent(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentCont(s[i]) {
			return false
		}
	}
	return true
}

func stripInlineComment(s string) string {
	start := 0
	if len(s) > 0 && (s[0] == '"' || s[0] == '\'') {
		if i := strings.IndexByte(s[1:], s[0]); i >= 0 {
			start = 1 + i + 1
		} else {
			return s
		}
	}
	for i := start; i < len(s)-1; i++ {
		if (s[i] == ' ' || s[i] == '\t') && s[i+1] == '#' {
			return strings.TrimRight(s[:i], " \t")
		}
	}
	return s
}

func stripQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}
