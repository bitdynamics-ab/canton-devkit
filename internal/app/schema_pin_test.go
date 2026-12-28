package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandlersSchemaPin_AllResponsesCarrySchemaVersion(t *testing.T) {
	checked := 0
	for name, file := range parseFeatureHandlers(t) {
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			body, ok := spec.Type.(*ast.StructType)
			if !ok || !strings.HasSuffix(spec.Name.Name, "Response") && !strings.HasSuffix(spec.Name.Name, "Payload") {
				return true
			}
			checked++
			if tag, ok := schemaVersionTag(body); !ok {
				t.Errorf("%s: type %s has no SchemaVersion field; every top-level response carries one", name, spec.Name.Name)
			} else if !strings.Contains(tag, `json:"schema_version"`) {
				t.Errorf("%s: type %s tags SchemaVersion %s, want json schema_version", name, spec.Name.Name, tag)
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("found no Response or Payload struct in any feature's http*.go")
	}
}

func TestHandlersSchemaPin_NoLiteralSchemaVersion(t *testing.T) {
	for name, file := range parseFeatureHandlers(t) {
		report := func(value ast.Expr) {
			if lit, ok := value.(*ast.BasicLit); ok {
				t.Errorf("%s sets schema_version to the literal %s, want types.SchemaVersion", name, lit.Value)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.KeyValueExpr:
				if isSchemaVersionKey(n.Key) {
					report(n.Value)
				}
			case *ast.AssignStmt:
				for i, target := range n.Lhs {
					if index, ok := target.(*ast.IndexExpr); ok && i < len(n.Rhs) && isSchemaVersionKey(index.Index) {
						report(n.Rhs[i])
					}
				}
			}
			return true
		})
	}
}

func parseFeatureHandlers(t *testing.T) map[string]*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "features", "*", "http*.go"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.ToSlash(path)] = file
	}
	if len(files) == 0 {
		t.Fatal("found no http*.go under internal/features")
	}
	return files
}

func schemaVersionTag(body *ast.StructType) (string, bool) {
	for _, field := range body.Fields.List {
		for _, name := range field.Names {
			if name.Name != "SchemaVersion" {
				continue
			}
			if field.Tag == nil {
				return "", true
			}
			return field.Tag.Value, true
		}
	}
	return "", false
}

func isSchemaVersionKey(key ast.Expr) bool {
	switch key := key.(type) {
	case *ast.BasicLit:
		return key.Value == `"schema_version"`
	case *ast.Ident:
		return key.Name == "SchemaVersion"
	}
	return false
}
