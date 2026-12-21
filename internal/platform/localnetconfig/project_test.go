package localnetconfig

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const projectlessTopology = "version: 1\nspliceVersion: 0.10.2\nvalidators: [{name: alpha}, {name: beta}]\n"

func TestParsePackagesKeyword(t *testing.T) {
	f := parseOK(t, projectlessTopology+"packages: project\n")
	if !f.Packages.Project || f.Packages.List != nil {
		t.Fatalf("packages = %+v", f.Packages)
	}
	for src, want := range map[string]string{
		"packages: projects\n":    `packages: expected a list of packages, or "project" for the Daml project DevKit runs from, got "projects"`,
		"packages: {dar: a}\n":    `packages: expected a list of packages, or "project" for the Daml project DevKit runs from, got a map`,
		"packages: \"project\"\n": "",
	} {
		_, issues := Parse([]byte(projectlessTopology + src))
		got := ""
		if len(issues) > 0 {
			got = issues[0].Path + ": " + issues[0].Message
		}
		if got != want {
			t.Errorf("%q: issue %q, want %q", src, got, want)
		}
	}
}

func TestEnclosingProjectFollowsDpm(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "multi-package.yaml"), "packages: [./app, ./tests]\n")
	writeFile(t, filepath.Join(root, "app", "daml.yaml"), "name: app\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(root, "tests", "daml.yaml"), "name: tests\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(root, "tools", "daml.yaml"), "name: tools\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(root, "app", "daml", "Main.daml"), "module Main where\n")
	alone := t.TempDir()
	writeFile(t, filepath.Join(alone, "daml.yaml"), "name: alone\nversion: 1.0.0\n")
	for start, want := range map[string]string{
		filepath.Join(root, "app"):         root,
		filepath.Join(root, "app", "daml"): root,
		root:                               root,
		filepath.Join(root, "tools"):       filepath.Join(root, "tools"),
		alone:                              alone,
		filepath.Join(alone, "sub"):        alone,
	} {
		if got := enclosingProject(start); got != want {
			t.Errorf("enclosingProject(%s) = %s, want %s", start, got, want)
		}
	}
}

func TestCurrentProjectPrefersDamlPackage(t *testing.T) {
	pkg := t.TempDir()
	writeFile(t, filepath.Join(pkg, "daml.yaml"), "name: app\nversion: 1.0.0\n")
	elsewhere := t.TempDir()
	writeFile(t, filepath.Join(elsewhere, "daml.yaml"), "name: other\nversion: 1.0.0\n")
	t.Chdir(elsewhere)

	t.Setenv(DamlPackageEnv, pkg)
	if got := CurrentProject(); got != (DamlProject{Dir: pkg, Default: true}) {
		t.Errorf("under dpm: %+v", got)
	}
	t.Setenv(DamlPackageEnv, "")
	if got := CurrentProject(); got != (DamlProject{Dir: elsewhere}) {
		t.Errorf("without dpm: %+v", got)
	}
}

func TestUseProject(t *testing.T) {
	dir := t.TempDir()
	dpm := DamlProject{Dir: dir, Default: true}
	direct := DamlProject{Dir: dir}
	for name, tc := range map[string]struct {
		packages string
		project  DamlProject
		want     []string
	}{
		"omitted under dpm":       {"", dpm, []string{dir}},
		"omitted without dpm":     {"", direct, nil},
		"keyword under dpm":       {"packages: project\n", dpm, []string{dir}},
		"keyword without dpm":     {"packages: project\n", direct, []string{dir}},
		"empty list under dpm":    {"packages: []\n", dpm, nil},
		"explicit list under dpm": {"packages: [{dar: a.dar}]\n", dpm, nil},
		"keyword and no project":  {"packages: project\n", DamlProject{Default: true}, nil},
		"null under dpm":          {"packages:\n", dpm, []string{dir}},
		"omitted and no project":  {"", DamlProject{Default: true}, nil},
	} {
		f := parseOK(t, projectlessTopology+tc.packages)
		f.UseProject(tc.project)
		var got []string
		for _, p := range f.Packages.List {
			if p.Project != "" {
				got = append(got, p.Project)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: projects %v, want %v", name, got, tc.want)
		}
	}
}

func TestProjectFor(t *testing.T) {
	saved := DamlProject{Dir: "/saved", Default: true}
	for name, tc := range map[string]struct {
		current, want DamlProject
	}{
		"dpm launch wins":           {DamlProject{Dir: "/now", Default: true}, DamlProject{Dir: "/now", Default: true}},
		"direct launch keeps saved": {DamlProject{Dir: "/now"}, saved},
		"no project keeps saved":    {DamlProject{}, saved},
	} {
		if got := ProjectFor(tc.current, saved); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
	if got := ProjectFor(DamlProject{Dir: "/now"}, DamlProject{}); got != (DamlProject{Dir: "/now"}) {
		t.Errorf("nothing saved: %+v", got)
	}
}

func TestValidateRefusesTheKeywordWithoutAProject(t *testing.T) {
	r := Check([]byte(projectlessTopology+"packages: project\n"), CheckOptions{})
	if r.Valid || r.Errors != 1 || r.Issues[0].Path != "packages" || r.Issues[0].Line != 4 || !strings.Contains(r.Issues[0].Message, "there is none") {
		t.Fatalf("report = %+v", r)
	}
}

func TestPlanUsesTheProjectDARs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "daml.yaml"), "name: settlement\nversion: 1.0.0\n")
	r := PlanReport([]byte(projectlessTopology), PlanOptions{Dirs: []string{root}, Project: DamlProject{Dir: root, Default: true}})
	if !r.Valid || len(r.Plan.Packages) != 1 {
		t.Fatalf("plan = %+v", r)
	}
	pkg := r.Plan.Packages[0]
	if pkg.Name != "settlement" || pkg.Path != root || !slices.Equal(pkg.UploadTo, []string{"alpha", "beta"}) || len(pkg.DARs) != 1 || pkg.DARs[0].Name != "settlement" {
		t.Errorf("package = %+v", pkg)
	}
	if n := len(r.Plan.Vetting); n != 2 {
		t.Errorf("vetting cells = %d, want alpha and beta on global", n)
	}
	r = PlanReport([]byte(projectlessTopology), PlanOptions{Dirs: []string{root}, Project: DamlProject{Dir: root}})
	if !r.Valid || len(r.Plan.Packages) != 0 {
		t.Errorf("a direct launch without packages planned %+v", r.Plan.Packages)
	}
}
