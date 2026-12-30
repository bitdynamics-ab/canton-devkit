package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const removalsFile = "SURFACE-REMOVED.txt"

func checkRemoved(root, basePath string) error {
	base, err := readEntries(basePath)
	if err != nil {
		return err
	}
	current, err := readEntries(filepath.Join(root, manifestFile))
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(root, removalsFile))
	if err != nil {
		return err
	}
	return compareRemoved(base, current, declaredRemovals(string(data)))
}

func compareRemoved(base, current, declared []string) error {
	var errs []error
	for _, entry := range base {
		if !slices.Contains(current, entry) && !slices.Contains(declared, entry) {
			errs = append(errs, fmt.Errorf("%q was removed; restore it, or add that line to %s if this is intended", entry, removalsFile))
		}
	}
	for _, entry := range declared {
		if slices.Contains(current, entry) {
			errs = append(errs, fmt.Errorf("%q is listed in %s but still exists", entry, removalsFile))
		}
	}
	return errors.Join(errs...)
}

func declaredRemovals(list string) []string {
	var entries []string
	for line := range strings.Lines(list) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			entries = append(entries, line)
		}
	}
	return entries
}

func readEntries(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	entries, err := surfaceEntries(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return entries, nil
}

func surfaceEntries(manifest string) ([]string, error) {
	var entries []string
	section, command := "", ""
	for line := range strings.Lines(manifest) {
		line = strings.TrimRight(line, "\r\n")
		flags, isFlags := strings.CutPrefix(line, "  flags: ")
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			section = line
		case section == "[CLI]" && isFlags && command != "":
			for flag := range strings.SplitSeq(flags, ", ") {
				name, _, _ := strings.Cut(flag, " (")
				entries = append(entries, command+" "+name)
			}
		case section == "[CLI]" && !strings.HasPrefix(line, " "):
			path, aliases, _ := strings.Cut(strings.TrimSuffix(line, " (hidden)"), " [aliases: ")
			command = path
			entries = append(entries, command)
			for alias := range strings.SplitSeq(strings.TrimSuffix(aliases, "]"), ", ") {
				if alias != "" {
					entries = append(entries, command+" alias "+alias)
				}
			}
		case section == "[Compose Profiles]":
			entries = append(entries, "profile "+line)
		case section == "[HTTP]":
			entries = append(entries, line)
		default:
			return nil, fmt.Errorf("cannot read line %q", line)
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("no surface entries")
	}
	return entries, nil
}
