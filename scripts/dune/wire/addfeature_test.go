package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/scripts/dune/internal/dunetest"
)

var widgetFiles = map[string]string{
	"internal/features/widget/feature.go": `package widget

import (
	"fmt"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/feature"
	"github.com/spf13/cobra"
)

func Feature(deps Deps) feature.Feature {
	return feature.Feature{
		Commands: []feature.Command{{
			Section: feature.Developing,
			Rank:    1000,
			Summary: "throwaway feature wired by convention",
			New: func(feature.CLI) *cobra.Command {
				return &cobra.Command{
					Use:   "widget",
					Short: "Throwaway feature",
					RunE: func(cmd *cobra.Command, _ []string) error {
						_, err := fmt.Fprintf(cmd.OutOrStdout(), "restore wired: %t\n", deps.RestoreState != nil)
						return err
					},
				}
			},
		}},
		Mount: func(mux *http.ServeMux, _ feature.HTTP) {
			mux.HandleFunc("GET /api/widget", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("widget"))
			})
		},
		Profiles: []string{"widget"},
	}
}
`,
	"internal/features/widget/deps.go": `package widget

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

type Deps struct {
	RestoreState func(name string, restore func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error
}
`,
}

func TestAddingAFeatureEditsNoSharedFile(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the whole binary in a temp copy of the module")
	}
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	root := dunetest.CopyModule(t, repo)
	before := dunetest.HashTree(t, root)
	for name, body := range widgetFiles {
		dunetest.WriteFile(t, filepath.Join(root, name), body)
	}
	src, err := generate(root)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if err := writeIfChanged(filepath.Join(root, generatedFile), src); err != nil {
		t.Fatal(err)
	}

	changed := dunetest.Changed(t, root, before)
	want := []string{generatedFile, "internal/features/widget/deps.go", "internal/features/widget/feature.go"}
	if !slices.Equal(changed, want) {
		t.Fatalf("adding a feature changed %v; want only the new folder and %s", changed, generatedFile)
	}

	bin := filepath.Join(root, "canton-devkit")
	build := exec.Command("go", "build", "-o", bin, "./cmd/canton-devkit")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	env := append(os.Environ(), "DO_NOT_TRACK=1", "NO_COLOR=1", "CANTON_DEVKIT_REGISTRY="+t.TempDir())
	run := func(args ...string) string {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		out, _ := cmd.CombinedOutput()
		return string(out)
	}

	if help := run("localnet", "--help"); !regexp.MustCompile(`\n\s+widget\s+throwaway feature wired by convention\n\n`).MatchString(help) {
		t.Errorf("localnet --help does not list widget last in its section:\n%s", help)
	}
	if out := run("localnet", "widget"); out != "restore wired: true\n" {
		t.Errorf("localnet widget = %q; want the lifecycle Deps filled", out)
	}
	if out := run("localnet", "up", "--name", "pin", "--profile", "bogus"); !strings.Contains(out, "supported profiles: observability, prometheus, grafana, tokens-v2, widget") {
		t.Errorf("localnet up --profile bogus does not list the widget profile:\n%s", out)
	}
	if body := dunetest.ServeAndGet(t, bin, env, "api/widget"); body != "widget" {
		t.Errorf("GET /api/widget = %q; want the widget route mounted", body)
	}
}
