package localnetconfig

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func darNames(dars []types.LocalNetConfigDAR) []string {
	var names []string
	for _, d := range dars {
		names = append(names, d.Name)
	}
	return names
}

func TestDiscoverDARsFollowsNestedProjects(t *testing.T) {
	root := t.TempDir()
	shared := t.TempDir()
	writeFile(t, filepath.Join(root, "multi-package.yaml"), "packages: [./core]\nprojects: [./child, child/, ./child]\n")
	writeFile(t, filepath.Join(root, "core", "daml.yaml"), "name: core\nversion: 1.0.0\n")
	writeFile(t, filepath.Join(root, "token", "daml.yaml"), "name: wrong-token\nversion: 9.9.9\n")
	writeFile(t, filepath.Join(root, "child", "multi-package.yaml"), "packages: [./token, ../core]\nprojects: [.., "+shared+"]\n")
	writeFile(t, filepath.Join(root, "child", "token", "daml.yaml"), "name: token\nversion: 2.0.0\n")
	writeFile(t, filepath.Join(shared, "multi-package.yaml"), "packages: [lib]\nprojects: ["+root+"]\n")
	writeFile(t, filepath.Join(shared, "lib", "daml.yaml"), "name: lib\nversion: 0.1.0\n")
	dars, err := DiscoverDARs(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(darNames(dars), ","); got != "core,token,lib" {
		t.Fatalf("dars = %s", got)
	}
	if dars[1].Path != filepath.Join(root, "child", "token", ".daml", "dist", "token-2.0.0.dar") {
		t.Errorf("child package resolved from the wrong manifest: %s", dars[1].Path)
	}
	if dars[2].Path != filepath.Join(shared, "lib", ".daml", "dist", "lib-0.1.0.dar") {
		t.Errorf("absolute project = %s", dars[2].Path)
	}
}

func TestDiscoverDARsNamesTheManifestOfABadReference(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no project file": {
			files: map[string]string{"README": ""},
			want:  "{root} has no daml.yaml or multi-package.yaml",
		},
		"missing package": {
			files: map[string]string{"multi-package.yaml": "packages: [./gone]\n"},
			want:  "{root}/multi-package.yaml lists ./gone, which has no daml.yaml",
		},
		"missing child project": {
			files: map[string]string{"multi-package.yaml": "projects: [./child]\n", "child/multi-package.yaml": "projects: [../nowhere]\n"},
			want:  "{root}/child/multi-package.yaml lists project ../nowhere, which has no multi-package.yaml",
		},
		"project listed as a package": {
			files: map[string]string{"multi-package.yaml": "packages: [./child]\n", "child/multi-package.yaml": "packages: []\n"},
			want:  "{root}/multi-package.yaml lists ./child, which has no daml.yaml; it has a multi-package.yaml, so list it under projects",
		},
		"package listed as a project": {
			files: map[string]string{"multi-package.yaml": "projects: [./app]\n", "app/daml.yaml": "name: app\nversion: 1.0.0\n"},
			want:  "{root}/multi-package.yaml lists project ./app, which has no multi-package.yaml; it has a daml.yaml, so list it under packages",
		},
		"broken child manifest": {
			files: map[string]string{"multi-package.yaml": "projects: [./child]\n", "child/multi-package.yaml": "projects: {\n"},
			want:  "{root}/child/multi-package.yaml: yaml:",
		},
		"broken nested package": {
			files: map[string]string{"multi-package.yaml": "projects: [./child]\n", "child/multi-package.yaml": "packages: [./app]\n", "child/app/daml.yaml": "name: [\n"},
			want:  "{root}/child/app/daml.yaml: yaml:",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for path, content := range tc.files {
				writeFile(t, filepath.Join(root, path), content)
			}
			_, err := DiscoverDARs(root)
			if want := strings.ReplaceAll(tc.want, "{root}", root); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("err = %v, want prefix %q", err, want)
			}
		})
	}
}
