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

func TestRunMovesFilesMatchingPatternTogether(t *testing.T) {
	dir := fixture(t)
	files := map[string]string{
		"internal/engine/pair_helper.go":    "package engine\n\nfunc helper() string { return \"h\" }\n",
		"internal/engine/pair_uses.go":      "package engine\n\nfunc Uses() string { return helper() }\n",
		"internal/engine/pair_uses_test.go": "package engine\n\nimport \"testing\"\n\nfunc TestUses(t *testing.T) {\n\tif Uses() != helper() {\n\t\tt.Fatal(\"Uses differs from helper\")\n\t}\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	spec := filepath.Join(t.TempDir(), "spec.txt")
	if err := os.WriteFile(spec, []byte("internal/engine/pair_*.go -> internal/features/pair\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := readTree(t, dir)
	for name, content := range files {
		delete(want, name)
		want[strings.Replace(name, "internal/engine/", "internal/features/pair/", 1)] = strings.Replace(content, "package engine", "package pair", 1)
	}

	mustRun(t, spec)

	assertTree(t, dir, want)
	if out, err := exec.Command("go", "test", "./...").CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
	if out := mustRun(t, spec); !strings.Contains(out, "already applied") {
		t.Fatalf("rerun output does not report the line applied:\n%s", out)
	}
}

func TestRunMovesFileExcludedByBuildConstraintsWithItsPattern(t *testing.T) {
	fixture(t)
	spec := filepath.Join(t.TempDir(), "spec.txt")
	writeFiles(t, map[string]string{
		spec:                                "internal/engine/lock_*.go -> internal/features/lock\n",
		"internal/engine/lock_default.go":   "//go:build !elsewhere\n\npackage engine\n\nfunc lock() string { return \"here\" }\n\nfunc Lock() string { return lock() }\n",
		"internal/engine/lock_elsewhere.go": "//go:build elsewhere\n\npackage engine\n\nfunc lock() string { return \"elsewhere\" }\n\nfunc Lock() string { return lock() }\n",
	})

	out := mustRun(t, spec)

	got, err := os.ReadFile("internal/features/lock/lock_elsewhere.go")
	if err != nil || string(got) != "//go:build elsewhere\n\npackage lock\n\nfunc lock() string { return \"elsewhere\" }\n\nfunc Lock() string { return lock() }\n" {
		t.Fatalf("lock_elsewhere.go = %q, %v; want it moved into package lock", got, err)
	}
	if !strings.Contains(out, "check by hand, excluded by build constraints: internal/engine/lock_elsewhere.go") {
		t.Fatalf("output does not flag the excluded file:\n%s", out)
	}
	for _, tags := range []string{"", "elsewhere"} {
		if out, err := exec.Command("go", "vet", "-tags="+tags, "./...").CombinedOutput(); err != nil {
			t.Fatalf("go vet -tags=%s: %v\n%s", tags, err, out)
		}
	}
	if out := mustRun(t, spec); !strings.Contains(out, "already applied") {
		t.Fatalf("rerun output does not report the line applied:\n%s", out)
	}
}

func TestRunRefusesPatternLineMergingAnotherSpecsStagedFiles(t *testing.T) {
	dir := fixture(t)
	specs := t.TempDir()
	alpha, beta := filepath.Join(specs, "alpha.txt"), filepath.Join(specs, "beta.txt")
	writeFiles(t, map[string]string{
		alpha:                          "internal/engine/cli*.go -> internal/features/alpha\n",
		beta:                           "internal/engine/cli*.go -> internal/features/beta\n",
		"internal/engine/cli_alpha.go": "package engine\n\nfunc Alpha() string { return \"a\" }\n",
	})
	mustRun(t, alpha)
	writeFiles(t, map[string]string{
		"internal/engine/cli_beta.go":      "package engine\n\nfunc Beta() string { return \"b\" }\n",
		"internal/engine/cli_beta_test.go": "package engine\n\nimport \"testing\"\n\nfunc TestBeta(t *testing.T) {\n\tif Beta() != \"b\" {\n\t\tt.Fatal(Beta())\n\t}\n}\n",
	})
	staged := readTree(t, dir)

	err := run([]string{alpha}, &bytes.Buffer{}, &bytes.Buffer{})

	if err == nil {
		t.Fatal("rerun of alpha moved beta's staged files")
	}
	for _, name := range []string{"internal/features/alpha", "internal/engine/cli_beta.go", "internal/engine/cli_beta_test.go"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("run error = %v, want it to name %s", err, name)
		}
	}
	assertTree(t, dir, staged)
	mustRun(t, beta)
	for _, spec := range []string{alpha, beta} {
		if out := mustRun(t, spec); !strings.Contains(out, "already applied") {
			t.Fatalf("rerun of %s does not report the line applied:\n%s", spec, out)
		}
	}
}

func TestRunMergesPatternIntoDestinationFilledEarlierInSameRun(t *testing.T) {
	fixture(t)
	spec := filepath.Join(t.TempDir(), "spec.txt")
	writeFiles(t, map[string]string{
		spec:                            "internal/ui/term -> internal/platform/term\ninternal/engine/term*.go -> internal/platform/term\n",
		"internal/engine/term_extra.go": "package engine\n\nfunc Extra() string { return \"x\" }\n",
	})

	mustRun(t, spec)

	if got, err := os.ReadFile("internal/platform/term/term_extra.go"); err != nil || !strings.HasPrefix(string(got), "package term\n") {
		t.Fatalf("term_extra.go = %q, %v; want it moved into package term", got, err)
	}
	if out := mustRun(t, spec); strings.Count(out, "already applied") != 2 {
		t.Fatalf("rerun output does not report both lines applied:\n%s", out)
	}
}

func TestRunRefusesPatternInSourceDirectory(t *testing.T) {
	spec := filepath.Join(t.TempDir(), "spec.txt")
	if err := os.WriteFile(spec, []byte("internal/*/widget.go -> internal/features/widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := run([]string{spec}, &bytes.Buffer{}, &bytes.Buffer{})

	if err == nil || !strings.Contains(err.Error(), "only the source file name may be a pattern") {
		t.Fatalf("run error = %v, want pattern refusal", err)
	}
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

func writeFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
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
