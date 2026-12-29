package darbuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	outputTailLines = 30
	killGrace       = 5 * time.Second
)

var tools = []string{"dpm", "daml"}

func Tool(pref string) (string, error) {
	if pref == "auto" {
		for _, name := range tools {
			if path, err := exec.LookPath(name); err == nil {
				return path, nil
			}
		}
		return "", errors.New("neither `dpm` nor `daml` was found on PATH; install DPM to build Daml projects")
	}
	if !slices.Contains(tools, pref) {
		return "", fmt.Errorf("--builder must be one of: auto, dpm, daml (got %q)", pref)
	}
	path, err := exec.LookPath(pref)
	if err != nil {
		return "", fmt.Errorf("`%s` not on PATH (was forced via --builder %s)", pref, pref)
	}
	return path, nil
}

func Env() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "DPM_RESOLUTION_FILE=") })
}

func Build(ctx context.Context, dir string, all bool) error {
	tool, err := Tool("auto")
	if err != nil {
		return err
	}
	args := []string{"build"}
	if all {
		args = append(args, "--all")
	}
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, Env(), killGrace
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s in %s: %w\n%s", filepath.Base(tool), strings.Join(args, " "), dir, err, lastLines(out.String()))
	}
	return nil
}

func lastLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-outputTailLines):], "\n")
}

func Stale(dar, packageDir string) (bool, error) {
	built, err := os.Stat(dar)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	stale := false
	err = filepath.WalkDir(packageDir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != packageDir && (d.Name() == ".daml" || d.Name() == ".git"):
			return filepath.SkipDir
		case d.IsDir() || filepath.Ext(path) != ".daml" && filepath.Ext(path) != ".yaml":
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(built.ModTime()) {
			stale = true
			return filepath.SkipAll
		}
		return nil
	})
	return stale, err
}
