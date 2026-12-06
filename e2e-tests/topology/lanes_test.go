package topology

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const gatesWorkflow = "../../.github/workflows/e2e-topology.yml"

var workflowLanes = []string{"NIGHTLY", "WEEKLY"}

func gateTests(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	var gates []string
	fset := token.NewFileSet()
	for _, file := range files {
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") && callsRequireTopologyE2E(fn) {
				gates = append(gates, fn.Name.Name)
			}
		}
	}
	slices.Sort(gates)
	return gates
}

func callsRequireTopologyE2E(fn *ast.FuncDecl) bool {
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "requireTopologyE2E" {
				found = true
			}
		}
		return !found
	})
	return found
}

func laneTests(t *testing.T) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile(gatesWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Env map[string]string `yaml:"env"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	lanes := map[string][]string{}
	for _, lane := range workflowLanes {
		pattern := workflow.Jobs["gates"].Env[lane]
		if pattern == "" {
			t.Fatalf("%s sets no %s lane on the gates job", gatesWorkflow, lane)
		}
		lanes[lane] = strings.Split(pattern, "|")
	}
	return lanes
}

func TestEveryGateRunsInAWorkflowLane(t *testing.T) {
	gates := gateTests(t)
	if len(gates) == 0 {
		t.Fatal("found no tests that call requireTopologyE2E")
	}
	lanes := laneTests(t)
	for _, gate := range gates {
		var in []string
		for _, lane := range workflowLanes {
			if slices.Contains(lanes[lane], gate) {
				in = append(in, lane)
			}
		}
		if len(in) != 1 {
			t.Errorf("%s runs in lanes %v of %s, want exactly one", gate, in, gatesWorkflow)
		}
	}
	for lane, tests := range lanes {
		for _, name := range tests {
			if !slices.Contains(gates, name) {
				t.Errorf("the %s lane names %q, which is not a test that calls requireTopologyE2E", lane, name)
			}
		}
	}
}
