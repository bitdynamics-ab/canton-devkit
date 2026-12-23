package docker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestThresholdParity_DoctorMatchesUp(t *testing.T) {
	root := repoRoot(t)
	files := []string{
		"internal/features/lifecycle/up.go",
		"internal/features/doctor/doctor.go",
		"internal/platform/preflight/preflight_gate.go",
	}

	want := map[string]string{
		"MinDiskBytes":           "docker.DefaultMinDiskBytes",
		"MinMemoryBytes":         "splice.MinMemoryFor",
		"RecommendedMemoryBytes": "splice.RecommendedMemoryFor",
	}

	for _, name := range files {
		t.Run(name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(name)), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			ast.Inspect(f, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || want[key.Name] == "" {
					return true
				}
				seen[key.Name] = true
				if !raisesAllowedFloor(kv.Value, want[key.Name]) {
					t.Errorf("%s:%d: %s = %s, want at least %s so doctor, up and the Web UI preflight agree",
						name, fset.Position(kv.Pos()).Line, key.Name, exprLiteral(kv.Value), want[key.Name])
				}
				return true
			})
			for field := range want {
				if !seen[field] {
					t.Errorf("%s no longer sets %s; list the file that sets it now", name, field)
				}
			}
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

func raisesAllowedFloor(expr ast.Expr, floor string) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return exprLiteral(expr) == floor
	}
	switch exprLiteral(call.Fun) {
	case floor:
		return true
	case "max":
		return slices.ContainsFunc(call.Args, func(arg ast.Expr) bool { return raisesAllowedFloor(arg, floor) })
	}
	return false
}

func TestRaisesAllowedFloor(t *testing.T) {
	for src, want := range map[string]bool{
		"splice.MinMemoryFor(v)":                 true,
		"max(splice.MinMemoryFor(v), plan.Min)":  true,
		"max(plan.Min, splice.MinMemoryFor(v))":  true,
		"max(plan.Min, 4<<30)":                   false,
		"min(splice.MinMemoryFor(v), plan.Min)":  false,
		"plan.MinMemoryFor(v)":                   false,
		"splice.MinMemoryFor(v) - 1":             false,
		"max(splice.RecommendedMemoryFor(v), 1)": false,
	} {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatal(err)
		}
		if got := raisesAllowedFloor(expr, "splice.MinMemoryFor"); got != want {
			t.Errorf("raisesAllowedFloor(%s) = %v, want %v", src, got, want)
		}
	}
}

func exprLiteral(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.CallExpr:
		return exprLiteral(e.Fun) + "(...)"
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
