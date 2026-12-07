package splice

import (
	"os"
	"path/filepath"
)

// We use ~/.canton-devkit (not ~/.canton): the latter is reserved by
// upstream Canton tooling.
func CacheRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".canton-devkit", "cache")
	}
	return filepath.Join(home, ".canton-devkit", "cache")
}

func ProjectDir(cacheRoot string, v Version) string {
	name := "splice-" + v.Tag
	if c := shortCommit(v.Commit); c != "" {
		name += "-" + c
	}
	return filepath.Join(cacheRoot, name)
}

func shortCommit(commit string) string {
	if len(commit) > 8 {
		return commit[:8]
	}
	return commit
}
