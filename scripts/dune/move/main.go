package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/imports"
)

const usage = `usage: go run ./scripts/dune/move [--dry-run] <spec>

Run from the module root. <spec> holds one "source -> destination" line per
move, paths relative to the module root, applied in order:

  internal/ui/term -> internal/platform/term
  internal/localnet/up.go -> internal/features/up

A source directory moves with its files and subdirectories into the
destination directory. A source .go file moves into the destination package,
together with its <name>_test.go when one exists: package clauses, references
to the package left behind, and every reference to the moved declarations are
rewritten. A source file name may be a pattern, as in
internal/ui/handlers/dar*.go: the matching files move together, so they may
use each other's unexported names. A moved file that build constraints
exclude from the current build gets only its package clause rewritten and
is listed to check by hand. Importers are rewritten in every case.
Applied lines are detected from the tree, so reruns converge. A file line
whose destination already holds files matching it is applied, so it refuses
to move new matches there, such as another feature's staged files, unless an
earlier line of the same run moved files into that destination.
A spec records one move. When a later spec moves the same file again, the
earlier spec stops rerunning cleanly; only the latest spec for a file reruns
as already applied.

`

type move struct {
	src, dst string
}

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "move:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("move", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dryRun := flags.Bool("dry-run", false, "print the plan without changing files")
	flags.Usage = func() {
		_, _ = fmt.Fprint(flags.Output(), usage)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errors.New("expected one spec file")
	}
	spec, err := os.ReadFile(flags.Arg(0))
	if err != nil {
		return err
	}
	moves, err := parseSpec(spec)
	if err != nil {
		return err
	}
	root := "."
	if *dryRun {
		tmp, err := os.MkdirTemp("", "dune-move-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		if err := copyModule(root, tmp); err != nil {
			return err
		}
		root = tmp
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return err
	}
	if root, err = filepath.Abs(root); err != nil {
		return err
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return fmt.Errorf("run from the module root: %w", err)
	}
	modPath := modfile.ModulePath(gomod)
	filled := map[string]bool{}
	for _, m := range moves {
		_, _ = fmt.Fprintf(stdout, "%s -> %s\n", m.src, m.dst)
		var actions []string
		if strings.HasSuffix(m.src, ".go") {
			actions, err = moveFile(root, modPath, m, filled[m.dst])
		} else {
			actions, err = movePackage(root, modPath, m)
		}
		for _, action := range actions {
			_, _ = fmt.Fprintf(stdout, "  %s\n", action)
		}
		if err != nil {
			return fmt.Errorf("%s -> %s: %w", m.src, m.dst, err)
		}
		if len(actions) == 0 {
			_, _ = fmt.Fprintln(stdout, "  already applied")
		}
		filled[m.dst] = filled[m.dst] || len(actions) > 0
	}
	return nil
}

func parseSpec(spec []byte) ([]move, error) {
	var moves []move
	for i, line := range strings.Split(string(spec), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		src, dst, ok := strings.Cut(line, "->")
		m := move{src: path.Clean(strings.TrimSpace(src)), dst: path.Clean(strings.TrimSpace(dst))}
		switch {
		case !ok:
			return nil, fmt.Errorf("spec line %d: want \"source -> destination\"", i+1)
		case !local(m.src) || !local(m.dst):
			return nil, fmt.Errorf("spec line %d: paths must be relative to the module root", i+1)
		case strings.ContainsAny(path.Dir(m.src), `*?[\`):
			return nil, fmt.Errorf("spec line %d: only the source file name may be a pattern", i+1)
		case strings.HasSuffix(m.dst, ".go"):
			return nil, fmt.Errorf("spec line %d: destination must be a package directory", i+1)
		case strings.HasPrefix(m.dst+"/", m.src+"/"), path.Dir(m.src) == m.dst:
			return nil, fmt.Errorf("spec line %d: destination is the source or inside it", i+1)
		}
		moves = append(moves, m)
	}
	return moves, nil
}

func local(p string) bool {
	return p != "." && filepath.IsLocal(filepath.FromSlash(p))
}

func movePackage(root, modPath string, m move) ([]string, error) {
	if !exists(filepath.Join(root, m.src)) && !exists(filepath.Join(root, m.dst)) {
		return nil, fmt.Errorf("neither %s nor %s exists", m.src, m.dst)
	}
	var actions []string
	if err := moveTree(root, m.src, m.dst, &actions); err != nil {
		return actions, err
	}
	removeEmptyDirs(root, path.Dir(m.src))
	err := rewriteImportPaths(root, modPath+"/"+m.src, modPath+"/"+m.dst, &actions)
	return actions, err
}

func moveTree(root, src, dst string, actions *[]string) error {
	entries, err := os.ReadDir(filepath.Join(root, src))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, dst), 0o755); err != nil {
		return err
	}
	for _, entry := range entries {
		from, to := path.Join(src, entry.Name()), path.Join(dst, entry.Name())
		switch {
		case !exists(filepath.Join(root, to)):
			if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
				return err
			}
			*actions = append(*actions, "move "+from+" -> "+to)
		case entry.IsDir():
			if err := moveTree(root, from, to, actions); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s and %s both exist", from, to)
		}
	}
	return os.Remove(filepath.Join(root, src))
}

func rewriteImportPaths(root, from, to string, actions *[]string) error {
	files, err := goFiles(root)
	if err != nil {
		return err
	}
	for _, name := range files {
		src, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte(`"`+from)) {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			return err
		}
		changed := false
		for _, spec := range file.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)
			if rest, ok := strings.CutPrefix(importPath, from); ok && (rest == "" || rest[0] == '/') {
				spec.Path.Value = strconv.Quote(to + rest)
				changed = true
			}
		}
		if !changed {
			continue
		}
		out, err := formatGo(name, fset, file)
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(root, name), out); err != nil {
			return err
		}
		*actions = append(*actions, "rewrite "+name)
	}
	return nil
}

func goFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			ignored := strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
				name == "testdata" || name == "vendor" || name == "node_modules"
			if p != root && (ignored || exists(filepath.Join(p, "go.mod"))) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".go") {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files, err
}

func formatGo(name string, fset *token.FileSet, file *ast.File) ([]byte, error) {
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, file); err != nil {
		return nil, err
	}
	return imports.Process(name, buf.Bytes(), &imports.Options{FormatOnly: true, Comments: true, TabIndent: true, TabWidth: 8})
}

func writeFile(name string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".dune-move-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), name)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func removeEmptyDirs(root, dir string) {
	for dir != "." && os.Remove(filepath.Join(root, dir)) == nil {
		dir = path.Dir(dir)
	}
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

func copyModule(src, dst string) error {
	return filepath.WalkDir(src, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case entry.IsDir() && p != src && (entry.Name() == ".git" || entry.Name() == "node_modules" || exists(filepath.Join(p, "go.mod"))):
			return filepath.SkipDir
		case entry.IsDir():
			return os.MkdirAll(target, 0o755)
		case entry.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case entry.Type().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o644)
		}
		return nil
	})
}
