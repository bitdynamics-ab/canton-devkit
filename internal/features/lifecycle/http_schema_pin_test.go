package lifecycle

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandlersSchemaPin_AllResponsesCarrySchemaVersion(t *testing.T) {
	pkg, err := readPackageStructs(".")
	if err != nil {
		t.Fatalf("scan package: %v", err)
	}
	if len(pkg) == 0 {
		t.Fatal("no structs found in the HTTP handler files — parser broken?")
	}

	suffixes := []string{"Response", "Payload"}
	checked := 0
	for name, fields := range pkg {
		if !endsWithAny(name, suffixes) {
			continue
		}
		checked++
		if _, hasSchema := fields["SchemaVersion"]; !hasSchema {
			t.Errorf("type %q (looks like a top-level response: ends in %v) is missing SchemaVersion field — central schema-pin contract requires it",
				name, suffixes)
			continue
		}
		if tag := fields["SchemaVersion"]; !strings.Contains(tag, `json:"schema_version"`) {
			t.Errorf("type %q SchemaVersion field has json tag %q, want schema_version",
				name, tag)
		}
	}
	if checked == 0 {
		t.Fatal("scanned no Response/Payload structs — heuristic regressed? Add a known type to suffixes.")
	}
}

func readPackageStructs(dir string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		if !strings.HasPrefix(e.Name(), "http") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			return nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				return true
			}
			fields := map[string]string{}
			for _, fld := range st.Fields.List {
				tag := ""
				if fld.Tag != nil {
					tag = fld.Tag.Value
				}
				for _, name := range fld.Names {
					fields[name.Name] = tag
				}
			}
			out[ts.Name.Name] = fields
			return true
		})
	}
	return out, nil
}

func endsWithAny(s string, suffixes []string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}
