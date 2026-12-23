package darbuild

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestEnv_DropsTheResolutionFileOfAnEnclosingDPM(t *testing.T) {
	t.Setenv("DPM_RESOLUTION_FILE", "/tmp/should-not-leak.yaml")
	t.Setenv("CDK_BUILDENV_SENTINEL", "keep-me")
	env := strings.Join(Env(), "\n")
	if strings.Contains(env, "DPM_RESOLUTION_FILE=") {
		t.Error("DPM_RESOLUTION_FILE leaked into the build environment")
	}
	if !strings.Contains(env, "CDK_BUILDENV_SENTINEL=keep-me") {
		t.Error("an unrelated variable was dropped")
	}
}

func TestTool(t *testing.T) {
	dir := t.TempDir()
	fakeTool(t, dir, "daml", "")
	t.Setenv("PATH", dir)
	if got, err := Tool("auto"); err != nil || filepath.Base(got) != "daml" {
		t.Fatalf("auto without dpm = %q, %v", got, err)
	}
	fakeTool(t, dir, "dpm", "")
	if got, err := Tool("auto"); err != nil || filepath.Base(got) != "dpm" {
		t.Fatalf("auto = %q, %v: dpm comes first", got, err)
	}
	if got, err := Tool("daml"); err != nil || filepath.Base(got) != "daml" {
		t.Fatalf("daml = %q, %v: a forced builder wins over dpm", got, err)
	}
	if _, err := Tool("make"); err == nil {
		t.Fatal("an unknown builder must be refused")
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := Tool("daml"); err == nil || !strings.Contains(err.Error(), "daml is not on PATH") {
		t.Fatalf("err = %v", err)
	}
	if _, err := Tool("auto"); err == nil || !strings.Contains(err.Error(), "neither dpm nor daml") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuild_PassesAllAndReportsTheOutputTail(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	ok := fakeTool(t, dir, "ok", `echo "$@" > `+log)
	if err := Build(context.Background(), ok, dir, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(log); strings.TrimSpace(string(got)) != "build --all" {
		t.Fatalf("args %q", got)
	}
	bad := fakeTool(t, dir, "bad", `echo "Asset.daml:3: parse error" >&2; exit 1`)
	err := Build(context.Background(), bad, dir, false)
	if err == nil || !strings.Contains(err.Error(), "parse error") || !strings.Contains(err.Error(), "bad build in") {
		t.Fatalf("err = %v", err)
	}
}

func TestStale(t *testing.T) {
	pkg := t.TempDir()
	write(t, filepath.Join(pkg, "daml.yaml"), "name: a")
	write(t, filepath.Join(pkg, "daml", "A.daml"), "module A where")
	dar := filepath.Join(pkg, ".daml", "dist", "a-1.0.0.dar")
	if stale, err := Stale(dar, pkg); err != nil || !stale {
		t.Fatalf("missing DAR: %v %v", stale, err)
	}
	write(t, dar, "dar")
	past := time.Now().Add(-time.Hour)
	for _, p := range []string{filepath.Join(pkg, "daml.yaml"), filepath.Join(pkg, "daml", "A.daml")} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	if stale, err := Stale(dar, pkg); err != nil || stale {
		t.Fatalf("fresh DAR: %v %v", stale, err)
	}
	write(t, filepath.Join(pkg, ".daml", "generated.daml"), "x")
	write(t, filepath.Join(pkg, "README.md"), "x")
	if stale, _ := Stale(dar, pkg); stale {
		t.Fatal("generated files and non-sources must not make the DAR stale")
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(pkg, "daml", "A.daml"), future, future); err != nil {
		t.Fatal(err)
	}
	if stale, _ := Stale(dar, pkg); !stale {
		t.Fatal("an edited source must make the DAR stale")
	}
}

func fakeTool(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fakes need a POSIX shell")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	path := filepath.Join(dir, name)
	write(t, path, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
