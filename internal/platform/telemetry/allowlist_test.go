package telemetry

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAllCallSitesAreAllowListed(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()

	var violations []string
	_ = filepathWalkGo(root, func(path string) {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if !isIncCall(call) || len(call.Args) != 2 {
				return true
			}
			chart, chartLit := stringLit(call.Args[0])
			if !chartLit {
				return true
			}
			if _, known := allowedCounters[chart]; !known {
				violations = append(violations, path+": unknown chart "+strconv.Quote(chart))
				return true
			}
			if bucket, bucketLit := stringLit(call.Args[1]); bucketLit {
				if !allowed(chart, bucket) {
					violations = append(violations, path+": "+chart+" bucket "+strconv.Quote(bucket)+" not allow-listed")
				}
			}
			return true
		})
	})
	if len(violations) > 0 {
		t.Fatalf("telemetry.Inc call sites violate the allow-list:\n  %s", strings.Join(violations, "\n  "))
	}
}

func TestTheDocsListEveryCounter(t *testing.T) {
	page, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "telemetry.md"))
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for line := range strings.Lines(string(page)) {
		if cells := strings.SplitN(line, "|", 3); len(cells) == 3 && strings.HasPrefix(cells[1], " `dpm/") {
			rows[strings.Trim(cells[1], " `")] = cells[2]
		}
	}
	for chart := range allowedCounters {
		if rows[chart] == "" {
			t.Errorf("docs/telemetry.md has no row for %s", chart)
		}
	}
	for _, screen := range uiFeatures {
		if !strings.Contains(rows["dpm/ui_feature"], "`"+screen+"`") {
			t.Errorf("the dpm/ui_feature row lacks %s", screen)
		}
	}
}

func isIncCall(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name == "Inc"
	case *ast.Ident:
		return fn.Name == "Inc"
	}
	return false
}

func stringLit(e ast.Expr) (string, bool) {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	if err != nil {
		return "", false
	}
	return s, true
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

func filepathWalkGo(root string, fn func(path string)) error {
	return walk(root, func(p string) {
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			fn(p)
		}
	})
}

func TestAllowListedChartsHaveAnEmitter(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	emitted := map[string]bool{}
	_ = filepathWalkGo(root, func(path string) {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 || (!isIncCall(call) && !isIncOnceCall(call)) {
				return true
			}
			if chart, lit := stringLit(call.Args[0]); lit {
				emitted[chart] = true
			}
			return true
		})
	})
	for chart := range allowedCounters {
		if !emitted[chart] {
			t.Errorf("chart %q is allow-listed but no telemetry.Inc or IncOnce call records it", chart)
		}
	}
}

func isIncOnceCall(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name == "IncOnce"
	case *ast.Ident:
		return fn.Name == "IncOnce"
	}
	return false
}

func TestAllowlist_RefusesBucketsNothingRecords(t *testing.T) {
	for _, c := range [][2]string{
		{"dpm/command", "diagnose"},
		{"dpm/command", "participants"},
		{"dpm/command", "network"},
		{"dpm/ui_feature", "participants"},
		{"dpm/ui_feature", "diagnostics"},
		{"dpm/ui_feature", "networks"},
		{"dpm/ui_feature", "pqs"},
		{"dpm/ui_feature", "topology"},
	} {
		if allowed(c[0], c[1]) {
			t.Errorf("allowed(%q,%q) = true, want false", c[0], c[1])
		}
	}
}
