package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
)

type movedFile struct {
	srcPath, srcName   string
	homePath, homeName string
}

type fileMove struct {
	moved    map[string]movedFile
	declared map[string]map[string]bool
	dstPath  string
	dstName  string
}

type textEdit struct {
	start, end int
	text       string
}

type fileRewrite struct {
	pkg   *packages.Package
	file  *ast.File
	edits []textEdit
	add   map[string]string
	drop  map[string]string
}

func moveFile(root, modPath string, m move, dstFilledThisRun bool) ([]string, error) {
	srcDir, pattern := path.Dir(m.src), path.Base(m.src)
	bases, err := sourceBases(filepath.Join(root, srcDir), pattern)
	if err != nil {
		return nil, err
	}
	if len(bases) == 0 {
		if applied, err := sourceBases(filepath.Join(root, m.dst), pattern); err != nil || len(applied) > 0 {
			return nil, err
		}
		return nil, fmt.Errorf("%s does not exist", m.src)
	}
	if !dstFilledThisRun {
		applied, err := sourceBases(filepath.Join(root, m.dst), pattern)
		if err != nil {
			return nil, err
		}
		if len(applied) > 0 {
			var staged []string
			for _, b := range bases {
				staged = append(staged, path.Join(srcDir, b))
			}
			return nil, fmt.Errorf("%s already holds files matching %s, so this line ran before; refusing to move %s into it", m.dst, pattern, strings.Join(staged, ", "))
		}
	}
	var srcFiles []string
	for _, b := range bases {
		if exists(filepath.Join(root, m.dst, b)) {
			return nil, fmt.Errorf("%s and %s both exist", path.Join(srcDir, b), path.Join(m.dst, b))
		}
		srcFiles = append(srcFiles, filepath.Join(root, srcDir, b))
	}
	dstName, err := packageName(filepath.Join(root, m.dst), path.Base(m.dst))
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	cfg := &packages.Config{
		Mode:  packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo,
		Dir:   root,
		Fset:  fset,
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, err
	}
	if packages.PrintErrors(pkgs) > 0 {
		return nil, errors.New("module does not type-check; fix it before moving files")
	}
	fm, err := newFileMove(fset, pkgs, srcFiles, modPath+"/"+m.dst, dstName)
	if err != nil {
		return nil, err
	}

	rewrites := map[string]*fileRewrite{}
	var order []string
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			name := fset.File(file.Pos()).Name()
			if _, seen := rewrites[name]; seen || !strings.HasPrefix(name, root+string(filepath.Separator)) {
				continue
			}
			rw, err := fm.rewrite(fset, pkg, file)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", relPath(root, name), err)
			}
			rewrites[name] = rw
			order = append(order, name)
		}
	}

	actions, err := untypedFiles(root, srcDir, m.dst, modPath+"/"+srcDir, rewrites)
	if err != nil {
		return nil, err
	}
	outputs := map[string][]byte{}
	var changed []string
	for _, name := range order {
		rw := rewrites[name]
		_, isMoved := fm.moved[name]
		if len(rw.edits) == 0 && !isMoved {
			continue
		}
		if outputs[name], err = rw.apply(fset); err != nil {
			return nil, fmt.Errorf("%s: %w", relPath(root, name), err)
		}
		if !isMoved {
			changed = append(changed, name)
		}
	}
	for _, srcFile := range srcFiles {
		if _, typed := fm.moved[srcFile]; !typed {
			if outputs[srcFile], err = renamePackage(srcFile, dstName); err != nil {
				return nil, fmt.Errorf("%s: %w", relPath(root, srcFile), err)
			}
		}
	}
	for _, name := range changed {
		if err := writeFile(name, outputs[name]); err != nil {
			return actions, err
		}
		actions = append(actions, "rewrite "+relPath(root, name))
	}
	if err := os.MkdirAll(filepath.Join(root, m.dst), 0o755); err != nil {
		return actions, err
	}
	for _, b := range bases {
		srcFile := filepath.Join(root, srcDir, b)
		if err := writeFile(filepath.Join(root, m.dst, b), outputs[srcFile]); err != nil {
			return actions, err
		}
		if err := os.Remove(srcFile); err != nil {
			return actions, err
		}
		actions = append(actions, "move "+path.Join(srcDir, b)+" -> "+path.Join(m.dst, b))
	}
	removeEmptyDirs(root, srcDir)
	return actions, nil
}

func sourceBases(dir, pattern string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return nil, err
	}
	var bases []string
	for _, match := range matches {
		base := filepath.Base(match)
		bases = append(bases, base)
		if companion := strings.TrimSuffix(base, ".go") + "_test.go"; !strings.HasSuffix(base, "_test.go") && !slices.Contains(matches, filepath.Join(dir, companion)) && exists(filepath.Join(dir, companion)) {
			bases = append(bases, companion)
		}
	}
	return bases, nil
}

func newFileMove(fset *token.FileSet, pkgs []*packages.Package, srcFiles []string, dstPath, dstName string) (*fileMove, error) {
	fm := &fileMove{moved: map[string]movedFile{}, declared: map[string]map[string]bool{}, dstPath: dstPath, dstName: dstName}
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			name := fset.File(file.Pos()).Name()
			if _, seen := fm.moved[name]; seen || !slices.Contains(srcFiles, name) {
				continue
			}
			mf := movedFile{srcPath: pkg.PkgPath, srcName: pkg.Name, homePath: dstPath, homeName: dstName}
			if strings.HasSuffix(pkg.PkgPath, "_test") {
				mf.homePath, mf.homeName = dstPath+"_test", dstName+"_test"
			}
			fm.moved[name] = mf
			if fm.declared[mf.srcPath] == nil {
				fm.declared[mf.srcPath] = map[string]bool{}
			}
			for declared := range declaredNames(file) {
				for _, home := range pkgs {
					if home.PkgPath == mf.homePath && home.Types.Scope().Lookup(declared) != nil {
						return nil, fmt.Errorf("%s already declares %s", mf.homePath, declared)
					}
				}
				fm.declared[mf.srcPath][declared] = true
			}
		}
	}
	return fm, nil
}

func declaredNames(file *ast.File) map[string]bool {
	names := map[string]bool{}
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			if decl.Recv == nil && decl.Name.Name != "init" {
				names[decl.Name.Name] = true
			}
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					names[spec.Name.Name] = true
				case *ast.ValueSpec:
					for _, id := range spec.Names {
						names[id.Name] = true
					}
				}
			}
		}
	}
	delete(names, "_")
	return names
}

func (fm *fileMove) rewrite(fset *token.FileSet, pkg *packages.Package, file *ast.File) (*fileRewrite, error) {
	rw := &fileRewrite{pkg: pkg, file: file, add: map[string]string{}, drop: map[string]string{}}
	mf, isMoved := fm.moved[fset.File(file.Pos()).Name()]
	home := pkg.PkgPath
	if isMoved {
		home = mf.homePath
		rw.replace(fset, file.Name.Pos(), file.Name.End(), mf.homeName)
	}
	qualified := map[*ast.Ident]bool{}
	var err error
	ast.Inspect(file, func(n ast.Node) bool {
		if err != nil {
			return false
		}
		switch n := n.(type) {
		case *ast.SelectorExpr:
			x, ok := n.X.(*ast.Ident)
			if !ok {
				return true
			}
			pkgName, ok := pkg.TypesInfo.Uses[x].(*types.PkgName)
			if !ok {
				return true
			}
			qualified[n.Sel] = true
			target := pkgName.Imported().Path()
			switch {
			case fm.declared[target][n.Sel.Name] && home == fm.dstPath, isMoved && target == fm.dstPath && home == fm.dstPath:
				rw.drop[target] = x.Name
				rw.replace(fset, x.Pos(), n.Sel.Pos(), "")
			case fm.declared[target][n.Sel.Name]:
				rw.drop[target] = x.Name
				var alias string
				if alias, err = rw.alias(fm.dstPath, fm.dstName); err == nil {
					rw.replace(fset, x.Pos(), x.End(), alias)
				}
			}
		case *ast.Ident:
			obj := pkg.TypesInfo.Uses[n]
			if qualified[n] || obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
				return true
			}
			objPath := obj.Pkg().Path()
			importable := token.IsExported(n.Name) && !strings.HasSuffix(objPath, "_test")
			var alias string
			switch {
			case isMoved && objPath == mf.srcPath && !fm.declared[objPath][n.Name]:
				if !importable {
					return fail(&err, fmt.Errorf("moved file uses %s, which stays in %s", n.Name, objPath))
				}
				alias, err = rw.alias(mf.srcPath, mf.srcName)
			case !isMoved && objPath == home && fm.declared[objPath][n.Name]:
				if !importable {
					return fail(&err, fmt.Errorf("uses %s, which moves to %s", n.Name, fm.dstPath))
				}
				alias, err = rw.alias(fm.dstPath, fm.dstName)
			default:
				return true
			}
			if err == nil {
				rw.replace(fset, n.Pos(), n.Pos(), alias+".")
			}
		}
		return true
	})
	return rw, err
}

func fail(dst *error, err error) bool {
	*dst = err
	return false
}

func (rw *fileRewrite) replace(fset *token.FileSet, start, end token.Pos, text string) {
	file := fset.File(start)
	rw.edits = append(rw.edits, textEdit{start: file.Offset(start), end: file.Offset(end), text: text})
}

func (rw *fileRewrite) alias(importPath, name string) (string, error) {
	for _, spec := range rw.file.Imports {
		local := rw.pkg.TypesInfo.PkgNameOf(spec)
		if local == nil {
			continue
		}
		switch {
		case local.Imported().Path() == importPath:
			return local.Name(), nil
		case local.Name() == name:
			return "", fmt.Errorf("import name %s is taken by %s", name, local.Imported().Path())
		}
	}
	rw.add[importPath] = name
	return name, nil
}

func (rw *fileRewrite) apply(fset *token.FileSet) ([]byte, error) {
	name := fset.File(rw.file.Pos()).Name()
	src, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rw.edits, func(a, b textEdit) int { return b.start - a.start })
	for _, e := range rw.edits {
		src = slices.Concat(src[:e.start], []byte(e.text), src[e.end:])
	}
	out := token.NewFileSet()
	file, err := parser.ParseFile(out, name, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	for importPath, local := range rw.drop {
		if usesName(file, local) {
			continue
		}
		for _, spec := range file.Imports {
			if p, _ := strconv.Unquote(spec.Path.Value); p == importPath {
				specName := ""
				if spec.Name != nil {
					specName = spec.Name.Name
				}
				astutil.DeleteNamedImport(out, file, specName, importPath)
				break
			}
		}
		for _, decl := range file.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.IMPORT && len(gen.Specs) == 1 {
				gen.Lparen, gen.Rparen = token.NoPos, token.NoPos
			}
		}
	}
	for importPath, local := range rw.add {
		if local == path.Base(importPath) {
			local = ""
		}
		astutil.AddNamedImport(out, file, local, importPath)
	}
	return formatGo(name, out, file)
}

func renamePackage(name, dstName string) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(file.Name.Name, "_test") {
		dstName += "_test"
	}
	file.Name.Name = dstName
	return formatGo(name, fset, file)
}

func usesName(file *ast.File, name string) bool {
	used := false
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == name {
				used = true
			}
		}
		return !used
	})
	return used
}

func packageName(dir, fallback string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	name := ""
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.PackageClauseOnly)
		if err != nil {
			return "", err
		}
		if !strings.HasSuffix(entry.Name(), "_test.go") {
			return file.Name.Name, nil
		}
		name = strings.TrimSuffix(file.Name.Name, "_test")
	}
	if name == "" {
		name = fallback
	}
	if !token.IsIdentifier(name) {
		return "", fmt.Errorf("%s is not a valid package name", name)
	}
	return name, nil
}

func untypedFiles(root, srcDir, dstDir, srcPath string, typed map[string]*fileRewrite) ([]string, error) {
	files, err := goFiles(root)
	if err != nil {
		return nil, err
	}
	var actions []string
	for _, name := range files {
		abs := filepath.Join(root, name)
		if _, ok := typed[abs]; ok {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), abs, nil, parser.ImportsOnly)
		if err != nil {
			return nil, err
		}
		affected := path.Dir(name) == srcDir || path.Dir(name) == dstDir
		for _, spec := range file.Imports {
			if p, _ := strconv.Unquote(spec.Path.Value); p == srcPath {
				affected = true
			}
		}
		if affected {
			actions = append(actions, "check by hand, excluded by build constraints: "+name)
		}
	}
	return actions, nil
}

func relPath(root, name string) string {
	rel, err := filepath.Rel(root, name)
	if err != nil {
		return name
	}
	return filepath.ToSlash(rel)
}
