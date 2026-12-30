package main

import (
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/app"
	"github.com/bitdynamics-ab/canton-devkit/internal/cli"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/tools/go/packages"
)

const usage = `usage: go run ./scripts/dune/surface
       make surface

Run anywhere inside the module. Writes SURFACE.txt with every registered CLI
command, alias, flag, compose profile, and HTTP route so public surface changes
appear as an explicit diff in pull requests. With -removed-since, checks for
removals instead of writing.

`

const manifestFile = "SURFACE.txt"

var defaultRoutePackages = []string{"./internal/features/...", "./internal/ui/..."}

var routeRegistrars = map[string]bool{"Handle": true, "HandleFunc": true}

type commandEntry struct {
	path    string
	aliases []string
	hidden  bool
	flags   []string
}

func main() {
	err := run(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "surface:", err)
		os.Exit(1)
	}
}

func run(args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("surface", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(flags.Output(), usage)
		flags.PrintDefaults()
	}
	removedSince := flags.String("removed-since", "", "older manifest; fail if an entry of it is gone and not listed in "+removalsFile)
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := moduleRoot()
	if err != nil {
		return err
	}
	if *removedSince != "" {
		return checkRemoved(root, *removedSince)
	}
	out, err := generate(root)
	if err != nil {
		return err
	}
	return writeIfChanged(filepath.Join(root, manifestFile), out)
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

func writeIfChanged(file string, content []byte) error {
	if current, err := os.ReadFile(file); err == nil && bytes.Equal(current, content) {
		return nil
	}
	return os.WriteFile(file, content, 0o644)
}

func generate(root string) ([]byte, error) {
	commands := collectCommands(cli.RootCommand(false), cli.RootCommand(true))
	profiles := app.Profiles()
	routes, err := collectRoutes(root, defaultRoutePackages...)
	if err != nil {
		return nil, err
	}
	return render(commands, profiles, routes), nil
}

func collectCommands(direct, dpm *cobra.Command) []commandEntry {
	dpmHidden := map[string]map[string]bool{}
	walkCommands(dpm, func(cmd *cobra.Command) {
		hidden := map[string]bool{}
		forEachLocalFlag(cmd, func(f *pflag.Flag) {
			if f.Hidden {
				hidden[f.Name] = true
			}
		})
		dpmHidden[pathBelowRoot(cmd)] = hidden
	})

	var entries []commandEntry
	walkCommands(direct, func(cmd *cobra.Command) {
		path := cmd.CommandPath()
		aliases := slices.Clone(cmd.Aliases)
		slices.Sort(aliases)
		var flagList []*pflag.Flag
		forEachLocalFlag(cmd, func(f *pflag.Flag) {
			flagList = append(flagList, f)
		})
		slices.SortFunc(flagList, func(a, b *pflag.Flag) int {
			return cmp.Compare(a.Name, b.Name)
		})
		formatted := make([]string, 0, len(flagList))
		for _, f := range flagList {
			formatted = append(formatted, formatFlag(f, dpmHidden[pathBelowRoot(cmd)][f.Name]))
		}
		entries = append(entries, commandEntry{
			path:    path,
			aliases: aliases,
			hidden:  cmd.Hidden,
			flags:   formatted,
		})
	})
	slices.SortFunc(entries, func(a, b commandEntry) int {
		return cmp.Compare(a.path, b.path)
	})
	return entries
}

func pathBelowRoot(cmd *cobra.Command) string {
	return strings.TrimPrefix(cmd.CommandPath(), cmd.Root().CommandPath())
}

func walkCommands(cmd *cobra.Command, visit func(*cobra.Command)) {
	visit(cmd)
	for _, sub := range cmd.Commands() {
		walkCommands(sub, visit)
	}
}

func forEachLocalFlag(cmd *cobra.Command, visit func(*pflag.Flag)) {
	seen := map[string]bool{}
	add := func(f *pflag.Flag) {
		if seen[f.Name] {
			return
		}
		seen[f.Name] = true
		visit(f)
	}
	cmd.PersistentFlags().VisitAll(add)
	cmd.LocalNonPersistentFlags().VisitAll(add)
}

func formatFlag(f *pflag.Flag, hiddenInDPM bool) string {
	name := "--" + f.Name
	if f.Shorthand != "" {
		name = "-" + f.Shorthand + ", " + name
	}
	switch {
	case f.Hidden:
		return name + " (hidden)"
	case hiddenInDPM:
		return name + " (direct-only)"
	default:
		return name
	}
}

func collectRoutes(root string, patterns ...string) ([]string, error) {
	cfg := &packages.Config{
		Dir:  root,
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedSyntax | packages.NeedFiles,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	var loadErrs []error
	for _, pkg := range pkgs {
		for _, e := range pkg.Errors {
			loadErrs = append(loadErrs, errors.New(e.Error()))
		}
	}
	if len(loadErrs) > 0 {
		return nil, errors.Join(loadErrs...)
	}

	seen := map[string]bool{}
	var routeErrs []error
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || !isServeMuxRouteCall(pkg.TypesInfo, call) {
					return true
				}
				if len(call.Args) == 0 {
					return true
				}
				tv := pkg.TypesInfo.Types[call.Args[0]]
				if tv.Value == nil || tv.Value.Kind() != constant.String {
					pos := pkg.Fset.Position(call.Pos())
					rel, err := filepath.Rel(root, pos.Filename)
					if err != nil {
						rel = pos.Filename
					}
					routeErrs = append(routeErrs, fmt.Errorf("%s:%d: HTTP route pattern must be a string literal or const so %s tracks every route",
						filepath.ToSlash(rel), pos.Line, manifestFile))
					return true
				}
				seen[constant.StringVal(tv.Value)] = true
				return true
			})
		}
	}
	if len(routeErrs) > 0 {
		return nil, errors.Join(routeErrs...)
	}

	routes := make([]string, 0, len(seen))
	for r := range seen {
		routes = append(routes, r)
	}
	slices.SortFunc(routes, compareRoutes)
	return routes, nil
}

func isServeMuxRouteCall(info *types.Info, call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !routeRegistrars[sel.Sel.Name] {
		return false
	}
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	if !ok {
		return false
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return false
	}
	recv := sig.Recv().Type()
	if ptr, ok := recv.(*types.Pointer); ok {
		recv = ptr.Elem()
	}
	named, ok := recv.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "net/http" && named.Obj().Name() == "ServeMux"
}

func compareRoutes(a, b string) int {
	aMethod, aPath := splitRoute(a)
	bMethod, bPath := splitRoute(b)
	return cmp.Or(cmp.Compare(aPath, bPath), cmp.Compare(aMethod, bMethod), cmp.Compare(a, b))
}

func splitRoute(pattern string) (method, path string) {
	fields := strings.Fields(pattern)
	if len(fields) >= 2 {
		return fields[0], fields[1]
	}
	return "", pattern
}

func render(commands []commandEntry, profiles []string, routes []string) []byte {
	var b strings.Builder
	b.WriteString("# Generated by make surface; DO NOT EDIT.\n\n[CLI]\n")
	for _, c := range commands {
		b.WriteString(c.path)
		if len(c.aliases) > 0 {
			fmt.Fprintf(&b, " [aliases: %s]", strings.Join(c.aliases, ", "))
		}
		if c.hidden {
			b.WriteString(" (hidden)")
		}
		b.WriteByte('\n')
		if len(c.flags) > 0 {
			fmt.Fprintf(&b, "  flags: %s\n", strings.Join(c.flags, ", "))
		}
	}
	b.WriteString("\n[Compose Profiles]\n")
	for _, p := range profiles {
		b.WriteString(p)
		b.WriteByte('\n')
	}
	b.WriteString("\n[HTTP]\n")
	for _, r := range routes {
		b.WriteString(r)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}
