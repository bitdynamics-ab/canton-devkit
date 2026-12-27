package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	surfaceCommand = regexp.MustCompile(`(?m)^\S+ localnet ([a-z][a-z -]*[a-z])`)
	surfaceRoute   = regexp.MustCompile(`(?m)^(?:[A-Z]+ )?/api/(\S+)$`)
)

func surfaceNames(root string) (map[string]bool, error) {
	surface, err := os.ReadFile(filepath.Join(root, surfaceFile))
	if err != nil {
		return nil, err
	}
	commands := surfaceCommand.FindAllStringSubmatch(string(surface), -1)
	routes := surfaceRoute.FindAllStringSubmatch(string(surface), -1)
	if len(commands) == 0 || len(routes) == 0 {
		return nil, fmt.Errorf("%s lists %d localnet commands and %d API routes; run make surface, or update scripts/dune/check for its new format", surfaceFile, len(commands), len(routes))
	}
	names := map[string]bool{}
	for _, command := range commands {
		for name := range strings.FieldsSeq(command[1]) {
			names[name] = true
		}
	}
	for _, route := range routes {
		for segment := range strings.SplitSeq(route[1], "/") {
			if !strings.HasPrefix(segment, "{") {
				names[segment] = true
			}
		}
	}
	features, err := os.ReadDir(filepath.Join(root, featuresDir))
	if err != nil {
		return nil, err
	}
	for _, f := range features {
		if f.IsDir() {
			names[f.Name()] = true
		}
	}
	return names, nil
}

func (m *module) typedNames(names map[string]bool) []string {
	var out []string
	for _, pkg := range m.pkgs {
		if strings.HasPrefix(m.dir(pkg), featuresDir) {
			continue
		}
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(n ast.Node) bool {
				var typed []string
				for _, value := range listedValues(n) {
					ast.Inspect(value, func(n ast.Node) bool {
						lit, ok := n.(*ast.BasicLit)
						if !ok {
							return true
						}
						v := pkg.TypesInfo.Types[lit].Value
						if v == nil || v.Kind() != constant.String {
							return true
						}
						name := strings.Trim(strings.TrimPrefix(constant.StringVal(v), "/api/"), "/")
						if names[name] && !slices.Contains(typed, name) {
							typed = append(typed, name)
						}
						return true
					})
				}
				if len(typed) <= maxTypedNames {
					return true
				}
				out = append(out, m.report(pkg, n, "types out the names %s; read them from the command tree or from what each feature.go declares, so a new feature does not edit this file", strings.Join(typed, ", ")))
				return false
			})
		}
	}
	return out
}

func listedValues(n ast.Node) []ast.Node {
	var values []ast.Node
	switch n := n.(type) {
	case *ast.CompositeLit:
		for _, elt := range n.Elts {
			values = append(values, elt)
		}
	case *ast.SwitchStmt:
		for _, clause := range n.Body.List {
			for _, expr := range clause.(*ast.CaseClause).List {
				values = append(values, expr)
			}
		}
	case *ast.CallExpr:
		for _, arg := range n.Args {
			if lit, ok := arg.(*ast.BasicLit); ok {
				values = append(values, lit)
			}
		}
	}
	return values
}
