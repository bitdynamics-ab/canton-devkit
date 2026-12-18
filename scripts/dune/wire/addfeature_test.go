package main

import (
	"bufio"
	"crypto/sha256"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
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
			Rank:    110,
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

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"

type Deps struct {
	RestoreState func(name string, restore func() (*registry.State, error)) error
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
	root := t.TempDir()
	for _, entry := range []string{"go.mod", "go.sum", "assets", "cmd", "internal", "scripts"} {
		copyTree(t, filepath.Join(repo, entry), filepath.Join(root, entry))
	}
	before := hashTree(t, root)
	for name, body := range widgetFiles {
		writeFile(t, filepath.Join(root, name), body)
	}
	src, err := generate(root)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if err := writeIfChanged(filepath.Join(root, generatedFile), src); err != nil {
		t.Fatal(err)
	}

	var changed []string
	for name, sum := range hashTree(t, root) {
		if prior, ok := before[name]; !ok || prior != sum {
			changed = append(changed, name)
		}
	}
	slices.Sort(changed)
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

	if help := run("localnet", "--help"); !regexp.MustCompile(`skills .*\n\s+widget\s+throwaway feature wired by convention\n`).MatchString(help) {
		t.Errorf("localnet --help does not list widget after skills:\n%s", help)
	}
	if out := run("localnet", "widget"); out != "restore wired: true\n" {
		t.Errorf("localnet widget = %q; want the lifecycle Deps filled", out)
	}
	if out := run("localnet", "up", "--name", "pin", "--profile", "bogus"); !strings.Contains(out, "supported profiles: observability, prometheus, grafana, tokens-v2, widget") {
		t.Errorf("localnet up --profile bogus does not list the widget profile:\n%s", out)
	}
	if body := serveAndGet(t, bin, env, "api/widget"); body != "widget" {
		t.Errorf("GET /api/widget = %q; want the widget route mounted", body)
	}
}

func serveAndGet(t *testing.T, bin string, env []string, path string) string {
	t.Helper()
	cmd := exec.Command(bin, "localnet", "ui", "--port", "0")
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	urls := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if url := regexp.MustCompile(`http://127\.0\.0\.1:\d+/`).FindString(scanner.Text()); url != "" {
				urls <- url
				_, _ = io.Copy(io.Discard, stdout)
				return
			}
		}
	}()
	var url string
	select {
	case url = <-urls:
	case <-time.After(30 * time.Second):
		t.Fatal("localnet ui never printed its URL")
	}
	resp, err := http.Get(url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case entry.IsDir() && p != src && entry.Name() == "testdata":
			return filepath.SkipDir
		case entry.IsDir():
			return os.MkdirAll(target, 0o755)
		case entry.Type().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o644)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func hashTree(t *testing.T, root string) map[string][sha256.Size]byte {
	t.Helper()
	sums := map[string][sha256.Size]byte{}
	err := filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		sums[filepath.ToSlash(rel)] = sha256.Sum256(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sums
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
