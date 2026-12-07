package docker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

func TestThresholdParity_DoctorMatchesUp(t *testing.T) {
	root := repoRoot(t)
	files := []string{
		filepath.Join(root, "internal", "localnet", "up.go"),
		filepath.Join(root, "internal", "localnet", "doctor.go"),
		filepath.Join(root, "internal", "ui", "handlers", "preflight.go"),
	}

	wantedFields := map[string]string{
		"MinMemoryBytes": "DefaultMinMemoryBytes",
		"MinDiskBytes":   "DefaultMinDiskBytes",
	}

	allowedCalls := map[string]struct{}{
		"splice.MinMemoryFor":         {},
		"splice.RecommendedMemoryFor": {},
	}

	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			body, err := os.ReadFile(path)
			if err != nil {
				if os.IsNotExist(err) {
					t.Skipf("%s not present on this branch — skipping; parity enforced when the file exists", path)
				}
				t.Fatalf("read %s: %v", path, err)
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, body, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok {
					return true
				}
				wantSel, watched := wantedFields[key.Name]
				if !watched {
					return true
				}
				if usesAllowedSelector(kv.Value, wantSel) {
					return true
				}
				if call, ok := kv.Value.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
						if x, ok := sel.X.(*ast.Ident); ok {
							qname := x.Name + "." + sel.Sel.Name
							if _, ok := allowedCalls[qname]; ok {
								return true
							}
						}
					}
				}
				literal := exprLiteral(kv.Value)
				t.Errorf("%s:%d: %s = %s — must reference docker.%s or the shared splice helper to keep `doctor && up` in sync",
					filepath.Base(path), fset.Position(kv.Pos()).Line,
					key.Name, literal, wantSel)
				return true
			})
		})
	}

	if DefaultMinDiskBytes == 0 || DefaultMinMemoryBytes == 0 {
		t.Errorf("DefaultMin* must be >0; got disk=%d memory=%d",
			DefaultMinDiskBytes, DefaultMinMemoryBytes)
	}
	if DefaultMinMemoryBytes > 64*1024*1024*1024 {
		t.Errorf("DefaultMinMemoryBytes = %d looks too large (suspicious typo?)",
			DefaultMinMemoryBytes)
	}
}

func usesAllowedSelector(expr ast.Expr, name string) bool {
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		return e.Sel.Name == name
	case *ast.Ident:
		return e.Name == name
	}
	return false
}

func exprLiteral(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e.Value
	case *ast.BinaryExpr:
		return exprLiteral(e.X) + " " + e.Op.String() + " " + exprLiteral(e.Y)
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok {
			return x.Name + "." + e.Sel.Name
		}
		return e.Sel.Name
	}
	return "<expr>"
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}
