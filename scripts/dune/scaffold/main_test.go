package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/scripts/dune/internal/dunetest"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRunRefusesNamesOutsideTheConvention(t *testing.T) {
	cases := map[string]string{
		"Topology":  "must be a lowercase Go identifier",
		"1x":        "must be a lowercase Go identifier",
		"foo_bar":   "must be a lowercase Go identifier",
		"func":      "is a Go keyword",
		"string":    "is a predeclared Go identifier",
		"main":      "is reserved",
		"feature":   "is reserved",
		"help":      "is reserved",
		"skills":    "internal/features/skills already exists",
		"lifecycle": "internal/features/lifecycle already exists",
		"ui":        "collides with the localnet ui command",
		"obs":       "collides with the localnet observability command",
		"tx":        "collides with the localnet tx command",
		"instances": "collides with the /api/instances routes mounted in internal/features/",
		"splice":    "collides with the /api/splice routes mounted in internal/features/versions/http.go",
		"version":   "collides with the /api/version routes mounted in internal/ui/router.go",
	}
	root := repoRoot(t)
	for name, want := range cases {
		var stdout, stderr bytes.Buffer
		err := run(root, []string{"--dry-run", name}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("scaffold %s = %v; want an error containing %q", name, err, want)
		}
		if stdout.Len() > 0 {
			t.Errorf("scaffold %s printed %q before refusing", name, stdout.String())
		}
	}
}

func TestRunRefusesBadFlags(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{nil, "expected one feature name"},
		{[]string{"gadget", "extra"}, "expected one feature name"},
		{[]string{"--deps", "Restore-State", "gadget"}, "is not a Go identifier"},
		{[]string{"--deps", "RestoreState,RestoreState", "gadget"}, "RestoreState is listed twice"},
		{[]string{"--section", "bogus", "gadget"}, "want one of lifecycle, developing"},
		{[]string{"--deps", "EnsureSharedStack", "gadget"}, "move that type to internal/platform first"},
	}
	root := repoRoot(t)
	for _, c := range cases {
		var stdout, stderr bytes.Buffer
		err := run(root, append([]string{"--dry-run"}, c.args...), &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("scaffold %v = %v; want an error containing %q", c.args, err, c.want)
		}
	}
}

func TestRunDryRunListsFilesAndWritesNothing(t *testing.T) {
	root := repoRoot(t)
	var stdout, stderr bytes.Buffer
	if err := run(root, []string{"gadget", "--deps", "RestoreState", "--dry-run"}, &stdout, &stderr); err != nil {
		t.Fatalf("dry run: %v\n%s", err, stderr.String())
	}
	want := strings.Join([]string{
		"internal/features/gadget/cli.go",
		"internal/features/gadget/cli_test.go",
		"internal/features/gadget/deps.go",
		"internal/features/gadget/feature.go",
		"internal/features/gadget/gadget.go",
		"internal/features/gadget/gadget_test.go",
		"internal/features/gadget/http.go",
		"internal/features/gadget/http_test.go",
		"internal/app/features_gen.go",
	}, "\n") + "\n"
	if stdout.String() != want {
		t.Errorf("dry run printed\n%s\nwant\n%s", stdout.String(), want)
	}
	if _, err := os.Stat(filepath.Join(root, "internal/features/gadget")); !os.IsNotExist(err) {
		t.Errorf("dry run created internal/features/gadget: %v", err)
	}
}

func TestScaffoldedFeaturesBuildLintAndWire(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and lints a temp copy of the module")
	}
	root := dunetest.CopyModule(t, repoRoot(t))
	before := dunetest.HashTree(t, root)
	command := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "DO_NOT_TRACK=1", "NO_COLOR=1", "CANTON_DEVKIT_REGISTRY="+t.TempDir())
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	mustRun := func(name string, args ...string) string {
		t.Helper()
		out, err := command(name, args...)
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return out
	}

	var stdout, stderr bytes.Buffer
	err := run(root, []string{"--deps", "Bogus", "gadget"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "no exported lifecycle.Bogus") {
		t.Fatalf("scaffold --deps Bogus = %v; want the generator's Deps name check", err)
	}
	if changed := dunetest.Changed(t, root, before); len(changed) > 0 {
		t.Fatalf("failed scaffold left %v behind", changed)
	}

	mustRun("go", "run", "./scripts/dune/scaffold", "gizmo")
	mustRun("go", "run", "./scripts/dune/scaffold", "--deps", "RestoreState,UIReachabilityCheck", "gadget")
	want := []string{"internal/app/features_gen.go"}
	for _, f := range []string{"cli.go", "cli_test.go", "feature.go", "http.go", "http_test.go", "gizmo.go", "gizmo_test.go"} {
		want = append(want, "internal/features/gizmo/"+f)
	}
	for _, f := range []string{"cli.go", "cli_test.go", "deps.go", "feature.go", "http.go", "http_test.go", "gadget.go", "gadget_test.go"} {
		want = append(want, "internal/features/gadget/"+f)
	}
	slices.Sort(want)
	changed := dunetest.Changed(t, root, before)
	if !slices.Equal(changed, want) {
		t.Fatalf("scaffold changed %v; want only the new folders and internal/app/features_gen.go", changed)
	}
	for _, name := range changed {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, name), nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(name, "internal/features/") && len(file.Comments) > 0 {
			t.Errorf("%s has comments; the scaffold emits none", name)
		}
	}

	scaffolded := dunetest.HashTree(t, root)
	if out, err := command("go", "run", "./scripts/dune/scaffold", "gizmo"); err == nil || !strings.Contains(out, "internal/features/gizmo already exists") {
		t.Errorf("rerunning scaffold gizmo = %v\n%s\nwant a refusal", err, out)
	}
	mustRun("go", "run", "./scripts/dune/wire")
	if changed := dunetest.Changed(t, root, scaffolded); len(changed) > 0 {
		t.Errorf("rerunning the scaffold and the generator changed %v", changed)
	}

	mustRun("go", "test", "./internal/features/gizmo/", "./internal/features/gadget/", "./internal/app/")
	mustRun("go", "test", "-run", "TestGeneratedWiringIsCurrent", "./scripts/dune/wire/")
	t.Run("lint", func(t *testing.T) {
		if _, err := exec.LookPath("golangci-lint"); err != nil {
			t.Skip("golangci-lint is not on PATH")
		}
		for _, config := range []string{".golangci.yml", ".golangci.boundaries.yml"} {
			if out, err := command("golangci-lint", "run", "--allow-parallel-runners", "--config", config, "./internal/features/gizmo/...", "./internal/features/gadget/...", "./internal/app/..."); err != nil {
				t.Errorf("golangci-lint --config %s: %v\n%s", config, err, out)
			}
		}
	})

	bin := filepath.Join(root, "canton-devkit")
	mustRun("go", "build", "-o", bin, "./cmd/canton-devkit")
	help := mustRun(bin, "localnet", "--help")
	if !regexp.MustCompile(`\nDEVELOPING\n─+\n(  \S.*\n)+  gizmo +show gizmo status\n  gadget +show gadget status\n\n`).MatchString(help) {
		t.Errorf("localnet --help does not append gizmo then gadget to the developing section:\n%s", help)
	}
	if out := mustRun(bin, "localnet", "gadget"); out != "gadget ok\n" {
		t.Errorf("localnet gadget = %q, want %q", out, "gadget ok\n")
	}
	env := append(os.Environ(), "DO_NOT_TRACK=1", "NO_COLOR=1", "CANTON_DEVKIT_REGISTRY="+t.TempDir())
	if body := dunetest.ServeAndGet(t, bin, env, "api/gizmo"); !strings.Contains(body, `"feature": "gizmo"`) {
		t.Errorf("GET /api/gizmo = %q; want the gizmo route mounted", body)
	}
}
