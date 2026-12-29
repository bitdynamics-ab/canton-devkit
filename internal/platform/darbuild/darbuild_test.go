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

func TestEnv(t *testing.T) {
	t.Setenv("DPM_RESOLUTION_FILE", "/tmp/should-not-leak.yaml")
	t.Setenv("CDK_BUILDENV_SENTINEL", "keep-me")

	env := Env()

	var sawSentinel bool
	for _, kv := range env {
		if strings.HasPrefix(kv, "DPM_RESOLUTION_FILE=") {
			t.Errorf("Env() leaked DPM_RESOLUTION_FILE into the child env: %q", kv)
		}
		if kv == "CDK_BUILDENV_SENTINEL=keep-me" {
			sawSentinel = true
		}
	}
	if !sawSentinel {
		t.Error("Env() dropped an unrelated env var (CDK_BUILDENV_SENTINEL) — it should only strip DPM_RESOLUTION_FILE")
	}
}

func TestTool(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if _, err := Tool("auto"); err == nil || !strings.Contains(err.Error(), "install DPM") {
		t.Errorf("no tool: %v", err)
	}
	for _, name := range []string{"daml", "dpm"} {
		want := script(t, bin, name, "exit 0")
		if got, err := Tool("auto"); err != nil || got != want {
			t.Errorf("auto = %q, %v, want %q", got, err, want)
		}
	}
	if _, err := Tool("make"); err == nil {
		t.Error("an unknown builder was accepted")
	}
}

func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake build tool is a shell script")
	}
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	script(t, bin, "dpm", `echo "$@" > args`)
	if err := Build(context.Background(), dir, true); err != nil {
		t.Fatal(err)
	}
	if args, _ := os.ReadFile(filepath.Join(dir, "args")); string(args) != "build --all\n" {
		t.Errorf("args = %q", args)
	}
	script(t, bin, "dpm", `echo "Main.daml:3: parse error"; exit 1`)
	if err := Build(context.Background(), dir, false); err == nil || !strings.Contains(err.Error(), "Main.daml:3: parse error") {
		t.Errorf("a failed build = %v", err)
	}
}

func TestStale(t *testing.T) {
	dir := t.TempDir()
	dar := filepath.Join(dir, ".daml", "dist", "a.dar")
	write := func(path string, age time.Duration) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	check := func(why string, want bool) {
		t.Helper()
		if got, err := Stale(dar, dir); err != nil || got != want {
			t.Errorf("%s: stale = %v, %v", why, got, err)
		}
	}
	write(filepath.Join(dir, "daml", "Main.daml"), 2*time.Hour)
	check("no DAR", true)
	write(dar, time.Hour)
	check("DAR newer than its source", false)
	write(filepath.Join(dir, "README.md"), 0)
	write(filepath.Join(dir, ".daml", "cache.yaml"), 0)
	check("other files changed", false)
	write(filepath.Join(dir, "daml.yaml"), 0)
	check("daml.yaml changed", true)
	if _, err := Stale(dar, filepath.Join(dir, "gone")); err == nil {
		t.Error("an unreadable project was not an error")
	}
}
