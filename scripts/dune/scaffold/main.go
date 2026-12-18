package main

import (
	"bytes"
	"embed"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/bitdynamics-ab/canton-devkit/internal/app"
	"github.com/bitdynamics-ab/canton-devkit/internal/cli/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/imports"
)

const usage = `usage: go run ./scripts/dune/scaffold [flags] <name>
       make feature NAME=<name> [ARGS="flags"]

Run from the module root. Creates internal/features/<name>/ with feature.go,
cli.go, http.go, an engine file <name>.go, and their tests, then runs
go run ./scripts/dune/wire so the new command appears last in its
localnet --help section and GET /api/<name> is mounted. <name> must be a new
lowercase Go identifier that no localnet command, alias, or /api/ route
prefix already uses. Existing files are never overwritten.

`

const (
	featuresDir   = "internal/features"
	generatedFile = "internal/app/features_gen.go"
	lifecycle     = "lifecycle"
	rankStep      = 10
)

var validName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

var reservedNames = map[string]string{
	"main":     "package main cannot be imported",
	"feature":  "it collides with the internal/platform/feature contract package",
	"internal": "the go tool hides internal folders from internal/app",
	"testdata": "the go tool ignores testdata folders",
	"vendor":   "the go tool reads vendor folders as dependencies",
	"help":     "cobra adds a help command to localnet",
}

var routeRegistrars = map[string]bool{"Handle": true, "HandleFunc": true}

//go:embed templates
var templates embed.FS

type depField struct {
	Name string
	Type string
}

type scaffold struct {
	Module     string
	Name       string
	Summary    string
	Section    string
	Rank       int
	Deps       []depField
	DepImports []string
}

func (s scaffold) HasDeps() bool {
	return len(s.Deps) > 0
}

type options struct {
	name    string
	summary string
	section string
	deps    []string
	dryRun  bool
}

func main() {
	err := run(".", os.Args[1:], os.Stdout, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "scaffold:", err)
		os.Exit(1)
	}
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	opts, err := parseArgs(args, stderr)
	if err != nil {
		return err
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return fmt.Errorf("run from the module root: %w", err)
	}
	commands := localnet.Commands()
	if err := checkName(root, opts.name, commands); err != nil {
		return err
	}
	s, err := plan(root, modfile.ModulePath(gomod), opts, commands)
	if err != nil {
		return err
	}
	files, err := render(s)
	if err != nil {
		return err
	}
	dir := path.Join(featuresDir, s.Name)
	if !opts.dryRun {
		if err := create(root, dir, files); err != nil {
			return err
		}
		if err := wire(root); err != nil {
			return errors.Join(err, os.RemoveAll(filepath.Join(root, dir)))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		_, _ = fmt.Fprintln(stdout, path.Join(dir, name))
	}
	_, _ = fmt.Fprintln(stdout, generatedFile)
	return nil
}

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var opts options
	var deps string
	flags := flag.NewFlagSet("scaffold", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&deps, "deps", "", "comma-separated lifecycle functions the feature's Deps hold, such as RestoreState,PutParty")
	flags.StringVar(&opts.section, "section", "developing", "localnet --help section of the new command")
	flags.StringVar(&opts.summary, "summary", "", "localnet --help summary of the new command (default \"show <name> status\")")
	flags.BoolVar(&opts.dryRun, "dry-run", false, "print the files without writing them")
	flags.Usage = func() {
		_, _ = fmt.Fprint(flags.Output(), usage)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	if flags.NArg() > 0 {
		opts.name = flags.Arg(0)
		if err := flags.Parse(flags.Args()[1:]); err != nil {
			return opts, err
		}
	}
	if opts.name == "" || flags.NArg() > 0 {
		flags.Usage()
		return opts, errors.New("expected one feature name")
	}
	if opts.summary == "" {
		opts.summary = "show " + opts.name + " status"
	}
	if deps != "" {
		opts.deps = strings.Split(deps, ",")
	}
	for i, dep := range opts.deps {
		if !token.IsIdentifier(dep) {
			return opts, fmt.Errorf("--deps %q: %q is not a Go identifier", deps, dep)
		}
		if slices.Contains(opts.deps[:i], dep) {
			return opts, fmt.Errorf("--deps %q: %s is listed twice", deps, dep)
		}
	}
	return opts, nil
}

func checkName(root, name string, commands []feature.Command) error {
	switch {
	case !validName.MatchString(name):
		return fmt.Errorf("feature name %q must be a lowercase Go identifier of ASCII letters and digits", name)
	case token.IsKeyword(name):
		return fmt.Errorf("feature name %q is a Go keyword", name)
	case types.Universe.Lookup(name) != nil:
		return fmt.Errorf("feature name %q is a predeclared Go identifier", name)
	case reservedNames[name] != "":
		return fmt.Errorf("feature name %q is reserved: %s", name, reservedNames[name])
	}
	dir := path.Join(featuresDir, name)
	if _, err := os.Lstat(filepath.Join(root, dir)); err == nil {
		return fmt.Errorf("%s already exists; the scaffold never overwrites a feature", dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if command, ok := commandNames(commands)[name]; ok {
		return fmt.Errorf("feature name %q collides with the localnet %s command", name, command)
	}
	routes, err := routePrefixes(root)
	if err != nil {
		return err
	}
	if file, ok := routes[name]; ok {
		return fmt.Errorf("feature name %q collides with the /api/%s routes mounted in %s", name, name, file)
	}
	return nil
}

func commandNames(commands []feature.Command) map[string]string {
	cli := app.CLI(false)
	names := map[string]string{}
	for _, c := range commands {
		cmd := c.New(cli)
		names[cmd.Name()] = cmd.Name()
		for _, alias := range cmd.Aliases {
			names[alias] = cmd.Name()
		}
	}
	return names
}

func routePrefixes(root string) (map[string]string, error) {
	prefixes := map[string]string{}
	fset := token.NewFileSet()
	for _, dir := range []string{featuresDir, "internal/ui"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if prefix, ok := routePrefix(n); ok && prefixes[prefix] == "" {
					prefixes[prefix] = filepath.ToSlash(rel)
				}
				return true
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return prefixes, nil
}

func routePrefix(n ast.Node) (string, bool) {
	call, ok := n.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !routeRegistrars[sel.Sel.Name] {
		return "", false
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	pattern, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	fields := strings.Fields(pattern)
	if len(fields) == 0 {
		return "", false
	}
	rest, ok := strings.CutPrefix(fields[len(fields)-1], "/api/")
	if !ok {
		return "", false
	}
	prefix, _, _ := strings.Cut(rest, "/")
	return prefix, prefix != ""
}

func plan(root, module string, opts options, commands []feature.Command) (scaffold, error) {
	s := scaffold{Module: module, Name: opts.name, Summary: opts.summary}
	var sections []string
	last := map[string]int{}
	for _, c := range commands {
		title := c.Section.String()
		if _, ok := last[title]; !ok {
			sections = append(sections, title)
		}
		last[title] = max(last[title], c.Rank)
	}
	rank, ok := last[opts.section]
	if !ok {
		return s, fmt.Errorf("--section %q: want one of %s", opts.section, strings.Join(sections, ", "))
	}
	s.Section = strings.ToUpper(opts.section[:1]) + opts.section[1:]
	s.Rank = rank + rankStep
	if len(opts.deps) == 0 {
		return s, nil
	}
	deps, imports, err := lifecycleDeps(root, module, opts.deps)
	if err != nil {
		return s, err
	}
	s.Deps = deps
	s.DepImports = imports
	return s, nil
}

func lifecycleDeps(root, module string, names []string) ([]depField, []string, error) {
	cfg := &packages.Config{Dir: root, Mode: packages.NeedName | packages.NeedTypes}
	pkgs, err := packages.Load(cfg, "./"+featuresDir+"/"+lifecycle)
	if err != nil {
		return nil, nil, err
	}
	if len(pkgs) != 1 || len(pkgs[0].Errors) > 0 {
		return nil, nil, fmt.Errorf("load %s/%s: %v", featuresDir, lifecycle, packagesErrors(pkgs))
	}
	scope := pkgs[0].Types.Scope()
	features := module + "/" + featuresDir + "/"
	imported := map[string]string{}
	var deps []depField
	for _, name := range names {
		fn, ok := scope.Lookup(name).(*types.Func)
		if !ok || !fn.Exported() {
			deps = append(deps, depField{Name: name, Type: "func()"})
			continue
		}
		var foreign []string
		typ := types.TypeString(fn.Type(), func(p *types.Package) string {
			if strings.HasPrefix(p.Path(), features) {
				foreign = append(foreign, p.Path())
			}
			imported[p.Path()] = p.Name()
			return p.Name()
		})
		if len(foreign) > 0 {
			return nil, nil, fmt.Errorf("--deps %s: lifecycle.%s has type %s, which uses %s; a feature cannot import another feature, so move that type to internal/platform first",
				name, name, typ, foreign[0])
		}
		deps = append(deps, depField{Name: name, Type: typ})
	}
	var imports []string
	for p, name := range imported {
		if name == path.Base(p) {
			imports = append(imports, strconv.Quote(p))
		} else {
			imports = append(imports, name+" "+strconv.Quote(p))
		}
	}
	slices.Sort(imports)
	return deps, imports, nil
}

func packagesErrors(pkgs []*packages.Package) error {
	var errs []error
	for _, pkg := range pkgs {
		for _, e := range pkg.Errors {
			errs = append(errs, e)
		}
	}
	return errors.Join(errs...)
}

func render(s scaffold) (map[string][]byte, error) {
	outputs := map[string]string{
		"feature.go":        "feature.go.tmpl",
		"cli.go":            "cli.go.tmpl",
		"cli_test.go":       "cli_test.go.tmpl",
		"http.go":           "http.go.tmpl",
		"http_test.go":      "http_test.go.tmpl",
		s.Name + ".go":      "engine.go.tmpl",
		s.Name + "_test.go": "engine_test.go.tmpl",
	}
	if s.HasDeps() {
		outputs["deps.go"] = "deps.go.tmpl"
	}
	tmpl, err := template.ParseFS(templates, "templates/*.tmpl")
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(outputs))
	for name, source := range outputs {
		var b bytes.Buffer
		if err := tmpl.ExecuteTemplate(&b, source, s); err != nil {
			return nil, err
		}
		src, err := imports.Process(name, b.Bytes(), nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w\n%s", name, err, b.Bytes())
		}
		files[name] = src
	}
	return files, nil
}

func create(root, dir string, files map[string][]byte) error {
	tmp, err := os.MkdirTemp(root, ".scaffold-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), src, 0o644); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(root, dir))
}

func wire(root string) error {
	cmd := exec.Command("go", "run", "./scripts/dune/wire")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go run ./scripts/dune/wire: %w\n%s", err, bytes.TrimSpace(out))
	}
	return nil
}
