package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
)

const nightlyLines = 2

type catalogue struct {
	ascending []string
	versions  map[string]splice.Version
	latest    string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, catalogue{splice.Supported(), splice.SupportedVersions, splice.LatestAlias}))
}

func run(args []string, stdout, stderr io.Writer, c catalogue) int {
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, "usage: matrix nightly|weekly")
		return 2
	}
	tags, err := c.lane(args[0])
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	out, err := json.Marshal(tags)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(out))
	return 0
}

func (c catalogue) lane(name string) ([]string, error) {
	newest := c.newestPerLine()
	switch name {
	case "weekly":
		return newest, nil
	case "nightly":
		tags := slices.Clone(newest[max(0, len(newest)-nightlyLines):])
		if !slices.Contains(tags, c.latest) {
			tags = append([]string{c.latest}, tags...)
		}
		return tags, nil
	}
	return nil, fmt.Errorf("unknown lane %q: want nightly or weekly", name)
}

func (c catalogue) newestPerLine() []string {
	var lines []string
	newest := map[string]string{}
	for _, tag := range c.ascending {
		v := c.versions[tag]
		if v.IsAlpha() {
			continue
		}
		if _, seen := newest[v.Major]; !seen {
			lines = append(lines, v.Major)
		}
		newest[v.Major] = tag
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = newest[line]
	}
	return out
}
