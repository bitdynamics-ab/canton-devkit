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
	"strings"
	"time"
)

const outputTailLines = 30

var outputGrace = 5 * time.Second

func Tool(pref string) (string, error) {
	switch pref {
	case "auto":
		for _, name := range []string{"dpm", "daml"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, nil
			}
		}
		return "", errors.New("neither dpm nor daml is on PATH; install DPM to build Daml projects")
	case "dpm", "daml":
		p, err := exec.LookPath(pref)
		if err != nil {
			return "", fmt.Errorf("%s is not on PATH", pref)
		}
		return p, nil
	}
	return "", fmt.Errorf("the builder must be auto, dpm or daml, not %q", pref)
}

func Env() []string {
	out := []string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "DPM_RESOLUTION_FILE=") {
			out = append(out, kv)
		}
	}
	return out
}

func Build(ctx context.Context, tool, dir string, all bool) error {
	args := []string{"build"}
	if all {
		args = append(args, "--all")
	}
	c := exec.CommandContext(ctx, tool, args...)
	c.Dir = dir
	c.Env = Env()
	var out bytes.Buffer
	c.Stdout = &out
	c.Stderr = &out
	c.WaitDelay = outputGrace
	cancelWithChildren(c)
	if err := c.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return fmt.Errorf("%s %s in %s: %w\n%s", filepath.Base(tool), strings.Join(args, " "), dir, err, tail(out.String(), outputTailLines))
	}
	return nil
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func Stale(dar, packageDir string) (bool, error) {
	info, err := os.Stat(dar)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	built := info.ModTime()
	errNewer := errors.New("newer")
	err = filepath.WalkDir(packageDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != packageDir && (d.Name() == ".daml" || d.Name() == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if !isSource(d.Name()) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.ModTime().After(built) {
			return errNewer
		}
		return nil
	})
	if errors.Is(err, errNewer) {
		return true, nil
	}
	return false, err
}

func isSource(name string) bool {
	return strings.HasSuffix(name, ".daml") || name == "daml.yaml" || name == "multi-package.yaml"
}
