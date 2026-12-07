package main

import (
	"bytes"
	"errors"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunMovesPackagesAndFiles(t *testing.T) {
	spec := absPath(t, "testdata/spec.txt")
	want := readTree(t, absPath(t, "testdata/after"))
	dir := fixture(t)

	mustRun(t, spec)

	assertTree(t, dir, want)
	for _, args := range [][]string{{"build", "./..."}, {"vet", "./..."}, {"test", "./..."}} {
		cmd := exec.Command("go", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

func TestRunTwiceIsNoOp(t *testing.T) {
	spec := absPath(t, "testdata/spec.txt")
	dir := fixture(t)
	mustRun(t, spec)
	applied := readTree(t, dir)

	out := mustRun(t, spec)

	assertTree(t, dir, applied)
	if got := strings.Count(out, "already applied"); got != 3 {
		t.Fatalf("rerun output reports %d applied lines, want 3:\n%s", got, out)
	}
}

func TestRunConvergesFromPartiallyAppliedSpec(t *testing.T) {
	spec := absPath(t, "testdata/spec.txt")
	want := readTree(t, absPath(t, "testdata/after"))
	lines, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	firstTwo := filepath.Join(t.TempDir(), "first-two.txt")
	if err := os.WriteFile(firstTwo, []byte(strings.Join(strings.SplitAfter(string(lines), "\n")[:2], "")), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := fixture(t)

	mustRun(t, firstTwo)
	mustRun(t, spec)

	assertTree(t, dir, want)
}

func TestRunConvergesFromHalfMovedPackage(t *testing.T) {
	spec := absPath(t, "testdata/spec.txt")
	want := readTree(t, absPath(t, "testdata/after"))
	dir := fixture(t)
	if err := os.MkdirAll("internal/platform/term", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("internal/ui/term/term.go", "internal/platform/term/term.go"); err != nil {
		t.Fatal(err)
	}

	mustRun(t, spec)

	assertTree(t, dir, want)
}

func TestDryRunPrintsPlanWithoutChangingFiles(t *testing.T) {
	spec := absPath(t, "testdata/spec.txt")
	dir := fixture(t)
	before := readTree(t, dir)

	plan := mustRun(t, "--dry-run", spec)

	assertTree(t, dir, before)
	if applied := mustRun(t, spec); plan != applied {
		t.Fatalf("dry-run plan differs from applied run\nplan:\n%s\napplied:\n%s", plan, applied)
	}
}

func TestRunRefusesFileMoveThatNeedsUnexportedName(t *testing.T) {
	dir := fixture(t)
	if err := os.WriteFile("internal/engine/helper.go", []byte("package engine\n\nfunc helper() string { return \"h\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("internal/engine/uses.go", []byte("package engine\n\nfunc Uses() string { return helper() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join(t.TempDir(), "spec.txt")
	if err := os.WriteFile(spec, []byte("internal/engine/uses.go -> internal/features/uses\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := readTree(t, dir)

	err := run([]string{spec}, &bytes.Buffer{}, &bytes.Buffer{})

	if err == nil || !strings.Contains(err.Error(), "helper") {
		t.Fatalf("run error = %v, want refusal naming helper", err)
	}
	assertTree(t, dir, before)
}

func TestHelpPrintsUsage(t *testing.T) {
	var stderr bytes.Buffer

	err := run([]string{"--help"}, &bytes.Buffer{}, &stderr)

	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr.String(), "source -> destination") {
		t.Fatalf("run --help = %v, stderr:\n%s", err, stderr.String())
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/before")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return dir
}

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := run(args, &stdout, &stderr); err != nil {
		t.Fatalf("run %v: %v\n%s%s", args, err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func absPath(t *testing.T, name string) string {
	t.Helper()
	abs, err := filepath.Abs(name)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func assertTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := readTree(t, dir)
	for name, content := range want {
		if got[name] != content {
			t.Errorf("%s:\ngot:\n%s\nwant:\n%s", name, got[name], content)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected file %s", name)
		}
	}
}
