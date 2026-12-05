package telemetry

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestAllCallSitesAreAllowListed walks every telemetry.Inc(...) call site
// in the repo and asserts: the chart literal is a known chart, and when
// the bucket is also a literal, (chart,bucket) is allow-listed. This
// catches a new counter or a typo'd bucket slipped past review — the
// allow-list is the single source of truth.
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
				return true // dynamic chart — can't statically check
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

func TestAllowlist_M1Additions(t *testing.T) {
	good := [][2]string{
		{"dpm/command", "check"},
		{"dpm/command", "diagnose"},
		{"dpm/command", "participants"},
		{"dpm/command", "network"},
		{"dpm/command", "topology"},
		{"dpm/command_exit", "check/fail"},
		{"dpm/command_exit", "participants/ok"},
		{"dpm/ui_feature", "participants"},
		{"dpm/ui_feature", "health"},
		{"dpm/ui_feature", "diagnostics"},
		{"dpm/ui_feature", "networks"},
		{"dpm/ui_feature", "pqs"},
		{"dpm/ui_feature", "topology"},
		{"dpm/invoker", "cli"},
		{"dpm/invoker", "dpm"},
		{"dpm/invoker", "ui"},
		{"dpm/invoker", "github_action"},
		{"dpm/ci_provider", "github_actions"},
		{"dpm/ci_provider", "gitlab"},
		{"dpm/ci_provider", "other"},
		{"dpm/ci_provider", "none"},
		{"dpm/profile", "default"},
		{"dpm/profile", "multi-sync"},
		{"dpm/profile", "yaml"},
		{"dpm/profile", "pqs"},
		{"dpm/network_kind", "devnet"},
		{"dpm/network_kind", "testnet"},
		{"dpm/network_kind", "mainnet"},
		{"dpm/network_kind", "other"},
		{"dpm/check_fail", "dar.vetted"},
	}
	for _, c := range good {
		if !allowed(c[0], c[1]) {
			t.Errorf("allowed(%q,%q) = false, want true", c[0], c[1])
		}
	}
	bad := [][2]string{
		{"dpm/invoker", "jenkins"},
		{"dpm/invoker", ""},
		{"dpm/ci_provider", "circleci"},
		{"dpm/profile", "observability"},
		{"dpm/network_kind", "localnet"},
		{"dpm/network_kind", "https://scan.example.com"},
		{"dpm/check_fail", ""},
		{"dpm/command", "remote"},
		{"dpm/command_exit", "diagnose/maybe"},
		{"dpm/ui_feature", "settings"},
	}
	for _, c := range bad {
		if allowed(c[0], c[1]) {
			t.Errorf("allowed(%q,%q) = true, want false", c[0], c[1])
		}
	}
}

func isIncCall(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr: // telemetry.Inc(...)
		return fn.Sel.Name == "Inc"
	case *ast.Ident: // Inc(...) inside the telemetry package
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
	// test runs in internal/telemetry → repo root is two levels up.
	abs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func filepathWalkGo(root string, fn func(path string)) error {
	return walk(root, func(p string) {
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			fn(p)
		}
	})
}
