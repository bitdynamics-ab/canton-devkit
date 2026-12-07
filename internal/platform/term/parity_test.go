package term

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var jsxToGo = map[string]string{
	"bg":          "Background",
	"panel":       "PanelBg",
	"panelBorder": "PanelBorder",
	"chrome":      "ChromeBg",
	"text":        "Text",
	"mid":         "Mid",
	"dim":         "Dim",
	"faint":       "Faint",
	"brand":       "Brand",
	"brandSoft":   "BrandSoft",
	"success":     "Success",
	"warn":        "Warn",
	"error":       "Error",
	"info":        "Info",
	"magenta":     "Magenta",
	"amber":       "Amber",
	"rose":        "Rose",
}

func TestPalette_MatchesTerminalJSX(t *testing.T) {
	jsxPath := findMockupFile(t, "terminal.jsx")
	body, err := os.ReadFile(jsxPath)
	if err != nil {
		t.Fatalf("read %s: %v", jsxPath, err)
	}

	re := regexp.MustCompile(`(?m)^\s+([a-zA-Z]+):\s*'(#[0-9A-Fa-f]+)'`)
	jsxColors := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(string(body), -1) {
		jsxColors[m[1]] = strings.ToUpper(m[2])
	}
	if len(jsxColors) == 0 {
		t.Fatalf("no JSX color tokens parsed from %s — regex out of date?", jsxPath)
	}

	colorGoPath := goPathOf(t, "color.go")
	goBody, err := os.ReadFile(colorGoPath)
	if err != nil {
		t.Fatalf("read %s: %v", colorGoPath, err)
	}
	reGo := regexp.MustCompile(`(?m)^\s+(\w+)\s*=\s*lipgloss\.Color\("(#[0-9A-Fa-f]+)"\)`)
	goColors := map[string]string{}
	for _, m := range reGo.FindAllStringSubmatch(string(goBody), -1) {
		goColors[m[1]] = strings.ToUpper(m[2])
	}

	for jsxName, goName := range jsxToGo {
		jsxHex, jsxOK := jsxColors[jsxName]
		if !jsxOK {
			t.Errorf("JSX token %q expected but not found in terminal.jsx", jsxName)
			continue
		}
		goHex, goOK := goColors[goName]
		if !goOK {
			t.Errorf("Go token %q expected but not found in color.go", goName)
			continue
		}
		if jsxHex != goHex {
			t.Errorf("palette drift: JSX %s=%s vs Go %s=%s",
				jsxName, jsxHex, goName, goHex)
		}
	}
}

func TestBoxKinds_DecisionTable(t *testing.T) {
	cases := map[BoxKind]string{
		BoxBrand:   "brand",
		BoxSuccess: "success",
		BoxWarn:    "warn",
		BoxError:   "error",
		BoxInfo:    "info",
	}
	for kind, label := range cases {
		got := Box(kind, "x")
		if !strings.Contains(got, "x") {
			t.Errorf("Box(%v) lost body content: %q", label, got)
		}
		if !strings.ContainsRune(got, BoxLeftBorderRune) {
			t.Errorf("Box(%v) missing left border (rune=%q): %q",
				label, BoxLeftBorderRune, got)
		}
	}
}

func TestStepKinds_DecisionTable(t *testing.T) {
	cases := map[StepKind]string{
		StepCheck:   Glyphs.Check,
		StepCross:   Glyphs.Cross,
		StepWarn:    Glyphs.Warn,
		StepPending: Glyphs.Pending,
		StepBusy:    Glyphs.Busy,
	}
	for kind, want := range cases {
		got := Step(kind, "label", "", "")
		if !strings.Contains(got, want) {
			t.Errorf("Step(%v) missing glyph %q: %q", kind, want, got)
		}
		if !strings.Contains(got, "label") {
			t.Errorf("Step(%v) missing label: %q", kind, got)
		}
	}
}

func TestSpinnerFrames_NonEmpty(t *testing.T) {
	if len(SpinnerFrames) < 4 {
		t.Errorf("SpinnerFrames too short (%d) — at least 4 frames needed for visible rotation",
			len(SpinnerFrames))
	}
	for i, f := range SpinnerFrames {
		if f == "" {
			t.Errorf("SpinnerFrames[%d] empty", i)
		}
	}
}

func TestPrompt_AllFieldsRender(t *testing.T) {
	got := Prompt("alice", "devbox", "~/work", "go test")
	for _, want := range []string{"alice", "devbox", "~/work", "go test", "❯"} {
		if !strings.Contains(got, want) {
			t.Errorf("Prompt missing %q: %q", want, got)
		}
	}
}

func goPathOf(t *testing.T, name string) string {
	t.Helper()
	_, this, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(this), name)
}

func findMockupFile(t *testing.T, name string) string {
	t.Helper()
	_, this, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(this)
	for i := 0; i < 6; i++ {
		try := filepath.Join(dir, "docs", "design", "mockups", name)
		if _, err := os.Stat(try); err == nil {
			return try
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("could not locate docs/design/mockups/%s walking up from %s", name, this)
	return ""
}
