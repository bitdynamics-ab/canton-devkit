package docker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestThresholdParity_DoctorMatchesUp pins the `doctor && up`
// shell-gating contract: BOTH surfaces must use the same Min*
// threshold numbers. The DefaultMin*Bytes constants in this package
// are shared by both sites, and this test enforces that nobody
// re-introduces drift by hand-rolling literals on either site.
//
// Strategy: parse up.go and localnet/doctor.go for the docker.Options
// struct literals they pass to RunPreflight; any MinMemoryBytes / MinDiskBytes
// value that is neither shared DefaultMin*Bytes nor the version-aware splice
// helper used by both surfaces is a regression.
func TestThresholdParity_DoctorMatchesUp(t *testing.T) {
	// Locate the two source files relative to this test (works
	// regardless of cwd).
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(here), "..", ".."))
	files := []string{
		filepath.Join(repoRoot, "internal", "localnet", "up.go"),
		filepath.Join(repoRoot, "internal", "localnet", "doctor.go"),
		// The Web UI preflight handler builds the same PreflightReport
		// and must use the same thresholds, or the CLI gate (`up`/
		// `doctor`) and the Create dialog's pre-flight gate (UI) drift.
		filepath.Join(repoRoot, "internal", "ui", "handlers", "preflight.go"),
	}

	wantedFields := map[string]string{
		"MinMemoryBytes": "DefaultMinMemoryBytes",
		"MinDiskBytes":   "DefaultMinDiskBytes",
	}

	// up.go uses splice.MinMemoryFor(version) /
	// splice.RecommendedMemoryFor(version) instead of the literal
	// docker.DefaultMin*Bytes. Allowed by the parity contract because
	// the splice helpers are invariant-pinned to be >= DefaultMin*Bytes
	// for every catalogued version — they can only RAISE the floor
	// above the doctor gate, never lower it.
	allowedCalls := map[string]struct{}{
		"splice.MinMemoryFor":         {},
		"splice.RecommendedMemoryFor": {},
	}

	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			body, err := os.ReadFile(path)
			if err != nil {
				// Skip rather than fail when the file is absent on this
				// branch; the parity check fires once it exists.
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
				// Allow either docker.DefaultMin* or bare
				// DefaultMin* (in case some future code lives
				// inside the docker package itself).
				if usesAllowedSelector(kv.Value, wantSel) || raisesAllowedFloor(kv.Value, allowedCalls) {
					return true
				}
				// Drift detected — produce a useful error with the literal we found.
				literal := exprLiteral(kv.Value)
				t.Errorf("%s:%d: %s = %s — must reference docker.%s or the shared splice helper to keep `doctor && up` in sync",
					filepath.Base(path), fset.Position(kv.Pos()).Line,
					key.Name, literal, wantSel)
				return true
			})
		})
	}

	// Cross-check the constants are positive and within sane
	// dev-machine bounds — a 0 would silently disable the check
	// in both surfaces.
	if DefaultMinDiskBytes == 0 || DefaultMinMemoryBytes == 0 {
		t.Errorf("DefaultMin* must be >0; got disk=%d memory=%d",
			DefaultMinDiskBytes, DefaultMinMemoryBytes)
	}
	if DefaultMinMemoryBytes > 64*1024*1024*1024 {
		t.Errorf("DefaultMinMemoryBytes = %d looks too large (suspicious typo?)",
			DefaultMinMemoryBytes)
	}
}

// usesAllowedSelector returns true if expr is either
// `docker.<name>` or bare `<name>`.
func usesAllowedSelector(expr ast.Expr, name string) bool {
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		return e.Sel.Name == name
	case *ast.Ident:
		return e.Name == name
	}
	return false
}

// exprLiteral renders a small ast.Expr back as text for the
// error message. We handle the only two shapes we actually
// expect (BasicLit and BinaryExpr like "4 * 1024 * 1024 * 1024")
// because go/printer would add a transitive dep we don't want.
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

func isAllowedCall(expr ast.Expr, allowed map[string]struct{}) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	_, ok = allowed[x.Name+"."+sel.Sel.Name]
	return ok
}

func raisesAllowedFloor(expr ast.Expr, allowed map[string]struct{}) bool {
	if isAllowedCall(expr, allowed) {
		return true
	}
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	if fn, ok := call.Fun.(*ast.Ident); !ok || fn.Name != "max" {
		return false
	}
	for _, arg := range call.Args {
		if isAllowedCall(arg, allowed) {
			return true
		}
	}
	return false
}

func TestRaisesAllowedFloor(t *testing.T) {
	allowed := map[string]struct{}{"splice.MinMemoryFor": {}}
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
		if got := raisesAllowedFloor(expr, allowed); got != want {
			t.Errorf("raisesAllowedFloor(%s) = %v, want %v", src, got, want)
		}
	}
}
