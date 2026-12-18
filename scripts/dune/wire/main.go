package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/types"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

const usage = `usage: go run ./scripts/dune/wire

Run anywhere inside the module; go generate ./internal/app runs it.
Every folder under internal/features declares its wiring in feature.go as
func Feature() feature.Feature, or func Feature(deps Deps) feature.Feature
when it needs lifecycle behavior. The generator writes
internal/app/features_gen.go, which calls each Feature in folder order and
fills every Deps field from the lifecycle function of the same name and type.

`

const (
	featuresDir      = "internal/features"
	generatedFile    = "internal/app/features_gen.go"
	reservedFile     = "feature.go"
	lifecycleFeature = "lifecycle"
	contractPkg      = "internal/platform/feature"
)

type wiredFeature struct {
	dir     string
	name    string
	path    string
	deps    []string
	hasDeps bool
}

func main() {
	err := run(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "wire:", err)
		os.Exit(1)
	}
}

func run(args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("wire", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprint(flags.Output(), usage) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := moduleRoot()
	if err != nil {
		return err
	}
	src, err := generate(root)
	if err != nil {
		return err
	}
	return writeIfChanged(filepath.Join(root, generatedFile), src)
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod above the working directory")
		}
		dir = parent
	}
}

func writeIfChanged(file string, src []byte) error {
	if current, err := os.ReadFile(file); err == nil && bytes.Equal(current, src) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, src, 0o644)
}

func generate(root string) ([]byte, error) {
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, err
	}
	modPath := modfile.ModulePath(gomod)
	dirs, err := featureDirs(root)
	if err != nil {
		return nil, err
	}
	patterns := make([]string, len(dirs))
	for i, dir := range dirs {
		patterns[i] = "./" + featuresDir + "/" + dir
	}
	cfg := &packages.Config{
		Dir:  root,
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedSyntax | packages.NeedFiles,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]*packages.Package, len(pkgs))
	var loadErrs []error
	for _, pkg := range pkgs {
		byPath[pkg.PkgPath] = pkg
		for _, e := range pkg.Errors {
			loadErrs = append(loadErrs, errors.New(e.Error()))
		}
	}
	if len(loadErrs) > 0 {
		return nil, errors.Join(loadErrs...)
	}
	lifecycle := byPath[modPath+"/"+featuresDir+"/"+lifecycleFeature]
	contract := modPath + "/" + contractPkg
	features := make([]wiredFeature, 0, len(dirs))
	for _, dir := range dirs {
		wf, err := inspect(byPath[modPath+"/"+featuresDir+"/"+dir], dir, contract, lifecycle)
		if err != nil {
			return nil, err
		}
		features = append(features, wf)
	}
	return render(features, contract)
}

func featureDirs(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, featuresDir))
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, featuresDir, entry.Name(), reservedFile)); err != nil {
			return nil, fmt.Errorf("features/%s has no %s; every feature folder declares its wiring in %s", entry.Name(), reservedFile, reservedFile)
		}
		dirs = append(dirs, entry.Name())
	}
	return dirs, nil
}

func inspect(pkg *packages.Package, dir, contract string, lifecycle *packages.Package) (wiredFeature, error) {
	where := "features/" + dir
	wf := wiredFeature{dir: dir, name: pkg.Name, path: pkg.PkgPath}
	if pkg.Name == path.Base(contract) {
		return wf, fmt.Errorf("%s: package name %q collides with the contract package; rename the feature", where, pkg.Name)
	}
	fn, ok := pkg.Types.Scope().Lookup("Feature").(*types.Func)
	if !ok {
		return wf, fmt.Errorf("%s/%s must declare func Feature() feature.Feature", where, reservedFile)
	}
	if file := filepath.Base(pkg.Fset.Position(fn.Pos()).Filename); file != reservedFile {
		return wf, fmt.Errorf("%s: Feature is declared in %s; declare it in %s", where, file, reservedFile)
	}
	sig := fn.Type().(*types.Signature)
	if sig.Results().Len() != 1 || !isNamed(sig.Results().At(0).Type(), contract, "Feature") {
		return wf, fmt.Errorf("%s/%s: Feature must return feature.Feature", where, reservedFile)
	}
	switch sig.Params().Len() {
	case 0:
		return wf, nil
	case 1:
	default:
		return wf, fmt.Errorf("%s/%s: Feature takes no parameters, or only the feature's Deps", where, reservedFile)
	}
	deps, ok := depsStruct(sig.Params().At(0).Type(), pkg.PkgPath)
	if !ok {
		return wf, fmt.Errorf("%s/%s: Feature takes no parameters, or only the feature's Deps", where, reservedFile)
	}
	if dir == lifecycleFeature {
		return wf, fmt.Errorf("%s: lifecycle has no Deps; Deps hold lifecycle functions for other features", where)
	}
	if lifecycle == nil {
		return wf, fmt.Errorf("%s: Deps are filled from features/%s, which does not exist", where, lifecycleFeature)
	}
	qualifier := func(p *types.Package) string { return p.Name() }
	wf.hasDeps = true
	for i := range deps.NumFields() {
		field := deps.Field(i)
		file := filepath.Base(pkg.Fset.Position(field.Pos()).Filename)
		owner, ok := lifecycle.Types.Scope().Lookup(field.Name()).(*types.Func)
		if !ok || !owner.Exported() {
			return wf, fmt.Errorf("%s %s field %s: no exported lifecycle.%s; Deps fields must be named after the lifecycle function they hold",
				where, file, field.Name(), field.Name())
		}
		if !types.Identical(owner.Type(), field.Type()) {
			return wf, fmt.Errorf("%s %s field %s: type %s does not match lifecycle.%s type %s; Deps fields must have the type of the lifecycle function they hold",
				where, file, field.Name(), types.TypeString(field.Type(), qualifier), field.Name(), types.TypeString(owner.Type(), qualifier))
		}
		wf.deps = append(wf.deps, field.Name())
	}
	return wf, nil
}

func isNamed(t types.Type, pkgPath, name string) bool {
	named, ok := t.(*types.Named)
	return ok && named.Obj().Name() == name && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == pkgPath
}

func depsStruct(t types.Type, pkgPath string) (*types.Struct, bool) {
	if !isNamed(t, pkgPath, "Deps") {
		return nil, false
	}
	s, ok := t.Underlying().(*types.Struct)
	return s, ok
}

func render(features []wiredFeature, contract string) ([]byte, error) {
	var b strings.Builder
	b.WriteString("// Code generated by go run ./scripts/dune/wire; DO NOT EDIT.\n\npackage app\n\nimport (\n")
	for _, f := range features {
		if f.name == path.Base(f.path) {
			fmt.Fprintf(&b, "\t%q\n", f.path)
		} else {
			fmt.Fprintf(&b, "\t%s %q\n", f.name, f.path)
		}
	}
	fmt.Fprintf(&b, "\t%q\n)\n\nfunc features() []feature.Feature {\n\treturn []feature.Feature{\n", contract)
	for _, f := range features {
		if !f.hasDeps {
			fmt.Fprintf(&b, "\t\t%s.Feature(),\n", f.name)
			continue
		}
		fmt.Fprintf(&b, "\t\t%s.Feature(%s.Deps{\n", f.name, f.name)
		for _, field := range f.deps {
			fmt.Fprintf(&b, "\t\t\t%s: %s.%s,\n", field, lifecycleFeature, field)
		}
		b.WriteString("\t\t}),\n")
	}
	b.WriteString("\t}\n}\n")
	return format.Source([]byte(b.String()))
}
