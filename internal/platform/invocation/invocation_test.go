package invocation

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestName(t *testing.T) {
	t.Cleanup(func() { SetViaDPM(false) })
	for viaDPM, want := range map[bool]string{true: "dpm", false: "canton-devkit"} {
		SetViaDPM(viaDPM)
		if got := Name(); got != want {
			t.Errorf("viaDPM=%t: Name() = %q, want %q", viaDPM, got, want)
		}
	}
}

func TestMessagesDoNotHardcodeTheCommandName(t *testing.T) {
	hardcoded := regexp.MustCompile(`(dpm|canton-devkit) localnet\b`)
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		files := token.NewFileSet()
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && hardcoded.MatchString(lit.Value) {
				t.Errorf("%s: use invocation.Name() instead of a fixed command name in %s", files.Position(lit.Pos()), lit.Value)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
