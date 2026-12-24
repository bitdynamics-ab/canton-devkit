package snapshotfile

import (
	"runtime"
	"strings"
	"unicode"
)

type Source struct {
	Path     string
	Uploaded bool
}

func (s Source) String() string {
	if s.Uploaded {
		return "the uploaded file"
	}
	return s.Path
}

func (s Source) Argument() string {
	if s.Uploaded {
		return "<file>"
	}
	return shellArgument(runtime.GOOS, s.Path)
}

func shellArgument(goos, path string) string {
	safe := "_@%+=:,./-"
	if goos == "windows" {
		safe += `\~`
	}
	needsQuotes := strings.ContainsFunc(path, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(safe, r)
	})
	switch {
	case !needsQuotes:
		return path
	case goos == "windows":
		return `"` + path + `"`
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
