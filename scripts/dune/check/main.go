package main

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

const usage = `usage: go run ./scripts/dune/check

Run at the module root; go test ./scripts/dune/check runs it on this repository.
It reports non-test code that breaks an ownership rule the import linter
cannot see:

  step owner       a progress step or operation declared in internal/platform
                   is used by at least two features
  operation wired  a feature lists every progress.Operation it declares in
                   feature.go
  state field      every field stored in registry.State is used outside the
                   registry package
  retyped list     a list does not spell out names that another package
                   already exports as constants
  typed names      a list, map, switch or call in shared code does not spell
                   out three or more command, route or feature names
  fixed name       a string type that a telemetry Record function takes holds
                   constants, never a string converted at runtime

`

const (
	platformDir  = "internal/platform/"
	featuresDir  = "internal/features/"
	progressPkg  = platformDir + "progress"
	typesPkg     = platformDir + "api/types"
	registryPkg  = platformDir + "registry"
	telemetryPkg = platformDir + "telemetry"

	surfaceFile   = "SURFACE.txt"
	maxTypedNames = 2
)

func main() {
	err := run(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprint(flags.Output(), usage) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	violations, err := check(".")
	if err != nil {
		return err
	}
	if len(violations) > 0 {
		return errors.New(strings.Join(violations, "\n"))
	}
	return nil
}

type module struct {
	root string
	path string
	pkgs []*packages.Package
}

func check(root string) ([]string, error) {
	m, err := load(root)
	if err != nil {
		return nil, err
	}
	state, err := m.named(registryPkg, "State")
	if err != nil {
		return nil, err
	}
	step, err := m.named(progressPkg, "Step")
	if err != nil {
		return nil, err
	}
	operation, err := m.named(progressPkg, "Operation")
	if err != nil {
		return nil, err
	}
	operationName, err := m.named(typesPkg, "Operation")
	if err != nil {
		return nil, err
	}
	counted, err := m.countedNames()
	if err != nil {
		return nil, err
	}
	names, err := surfaceNames(m.root)
	if err != nil {
		return nil, err
	}
	violations := slices.Concat(
		m.sharedByOneFeature(step, operation, operationName),
		m.unwiredOperations(operation),
		m.unusedStateFields(state),
		m.retypedLists(),
		m.typedNames(names),
		m.convertedNames(counted),
	)
	slices.Sort(violations)
	return violations, nil
}

func load(root string) (*module, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, err
	}
	pkgs, err := packages.Load(&packages.Config{
		Dir: root,
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps |
			packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo,
	}, "./internal/...")
	if err != nil {
		return nil, err
	}
	var loadErrs []error
	for _, pkg := range pkgs {
		for _, e := range pkg.Errors {
			loadErrs = append(loadErrs, e)
		}
	}
	return &module{root: root, path: modfile.ModulePath(gomod), pkgs: pkgs}, errors.Join(loadErrs...)
}

func (m *module) dir(pkg *packages.Package) string {
	return strings.TrimPrefix(pkg.PkgPath, m.path+"/")
}

func (m *module) named(dir, name string) (*types.Named, error) {
	for _, pkg := range m.pkgs {
		if m.dir(pkg) != dir {
			continue
		}
		if obj, ok := pkg.Types.Scope().Lookup(name).(*types.TypeName); ok {
			if named, ok := obj.Type().(*types.Named); ok {
				return named, nil
			}
		}
	}
	return nil, fmt.Errorf("%s declares no type %s; update scripts/dune/check with its new home", dir, name)
}

func (m *module) report(pkg *packages.Package, at interface{ Pos() token.Pos }, format string, args ...any) string {
	pos := pkg.Fset.Position(at.Pos())
	file, err := filepath.Rel(m.root, pos.Filename)
	if err != nil {
		file = pos.Filename
	}
	return fmt.Sprintf("%s:%d: ", filepath.ToSlash(file), pos.Line) + fmt.Sprintf(format, args...)
}

func isAny(t types.Type, wanted ...*types.Named) bool {
	return slices.ContainsFunc(wanted, func(w *types.Named) bool { return types.Identical(t, w) })
}

func (m *module) sharedByOneFeature(vocabulary ...*types.Named) []string {
	var out []string
	for _, owner := range m.pkgs {
		if !strings.HasPrefix(m.dir(owner), platformDir) {
			continue
		}
		for _, name := range owner.Types.Scope().Names() {
			obj := owner.Types.Scope().Lookup(name)
			if _, isType := obj.(*types.TypeName); isType || !isAny(obj.Type(), vocabulary...) {
				continue
			}
			var users []string
			for _, pkg := range m.pkgs {
				if feature, ok := strings.CutPrefix(m.dir(pkg), featuresDir); ok && uses(pkg, obj) {
					users = append(users, feature)
				}
			}
			if len(users) < 2 {
				out = append(out, m.report(owner, obj, "%s is used by %d feature(s) %v; declare it in the feature that reports it", name, len(users), users))
			}
		}
	}
	return out
}

func uses(pkg *packages.Package, obj types.Object) bool {
	for _, used := range pkg.TypesInfo.Uses {
		if used == obj {
			return true
		}
	}
	return false
}

func (m *module) unwiredOperations(operation *types.Named) []string {
	var out []string
	for _, pkg := range m.pkgs {
		if !strings.HasPrefix(m.dir(pkg), featuresDir) {
			continue
		}
		wired := map[types.Object]bool{}
		for ident, obj := range pkg.TypesInfo.Uses {
			if filepath.Base(pkg.Fset.Position(ident.Pos()).Filename) == "feature.go" {
				wired[obj] = true
			}
		}
		for _, name := range pkg.Types.Scope().Names() {
			obj := pkg.Types.Scope().Lookup(name)
			if v, ok := obj.(*types.Var); ok && isAny(v.Type(), operation) && !wired[obj] {
				out = append(out, m.report(pkg, obj, "%s is not listed in Operations in feature.go, so the Web UI never learns its steps", name))
			}
		}
	}
	return out
}

func (m *module) unusedStateFields(state *types.Named) []string {
	registry := state.Obj().Pkg()
	unused := map[*types.Var]string{}
	seen := map[*types.Named]bool{}
	var collect func(types.Type)
	collect = func(t types.Type) {
		switch t := t.(type) {
		case *types.Pointer:
			collect(t.Elem())
		case *types.Slice:
			collect(t.Elem())
		case *types.Map:
			collect(t.Elem())
		case *types.Named:
			fields, ok := t.Underlying().(*types.Struct)
			if !ok || t.Obj().Pkg() != registry || seen[t] {
				return
			}
			seen[t] = true
			for field := range fields.Fields() {
				unused[field] = t.Obj().Name() + "." + field.Name()
				collect(field.Type())
			}
		}
	}
	collect(state)

	var owner *packages.Package
	for _, pkg := range m.pkgs {
		if pkg.Types == registry {
			owner = pkg
			continue
		}
		for _, obj := range pkg.TypesInfo.Uses {
			if field, ok := obj.(*types.Var); ok {
				delete(unused, field)
			}
		}
	}
	var out []string
	for field, name := range unused {
		out = append(out, m.report(owner, field, "%s is stored in state.json but nothing outside the registry uses it; add it with the code that needs it", name))
	}
	return out
}

func (m *module) retypedLists() []string {
	exported := map[*packages.Package]map[string]string{}
	for _, pkg := range m.pkgs {
		names := map[string]string{}
		for _, name := range pkg.Types.Scope().Names() {
			if c, ok := pkg.Types.Scope().Lookup(name).(*types.Const); ok && c.Exported() && c.Val().Kind() == constant.String {
				names[constant.StringVal(c.Val())] = pkg.Name + "." + name
			}
		}
		exported[pkg] = names
	}
	var out []string
	for _, pkg := range m.pkgs {
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(n ast.Node) bool {
				list, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				values, ok := stringLiterals(pkg, list)
				if !ok {
					return true
				}
				for _, other := range m.pkgs {
					if other == pkg {
						continue
					}
					var constants []string
					for _, v := range values {
						if name, ok := exported[other][v]; ok {
							constants = append(constants, name)
						}
					}
					if len(constants) == len(values) {
						out = append(out, m.report(pkg, list, "the list retypes %s; use the constants, and move them to internal/platform if a feature owns them", strings.Join(constants, ", ")))
						return true
					}
				}
				return true
			})
		}
	}
	return out
}

func stringLiterals(pkg *packages.Package, list *ast.CompositeLit) ([]string, bool) {
	switch pkg.TypesInfo.TypeOf(list).Underlying().(type) {
	case *types.Slice, *types.Array:
	default:
		return nil, false
	}
	if len(list.Elts) < 2 {
		return nil, false
	}
	values := make([]string, 0, len(list.Elts))
	for _, elt := range list.Elts {
		lit, ok := elt.(*ast.BasicLit)
		if !ok {
			return nil, false
		}
		value := pkg.TypesInfo.Types[lit].Value
		if value == nil || value.Kind() != constant.String {
			return nil, false
		}
		values = append(values, constant.StringVal(value))
	}
	return values, true
}
