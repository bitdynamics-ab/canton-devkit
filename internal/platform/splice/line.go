package splice

import (
	"slices"
	"strconv"
	"strings"
)

func IsNewerLine(line, than string) bool {
	a, okA := lineNumbers(line)
	b, okB := lineNumbers(than)
	return okA && okB && slices.Compare(a, b) > 0
}

func lineNumbers(line string) ([]int, bool) {
	parts := strings.Split(line, ".")
	out := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}

func SupportedLines() []string {
	var lines []string
	for _, tag := range Supported() {
		if v := SupportedVersions[tag]; !v.IsAlpha() && !slices.Contains(lines, v.Major) {
			lines = append(lines, v.Major)
		}
	}
	return lines
}

func SupportedLinesText() string {
	lines := SupportedLines()
	last := len(lines) - 1
	if last == 0 {
		return lines[0]
	}
	return strings.Join(lines[:last], ", ") + " and " + lines[last]
}

func LineWarning(line, used string) string {
	switch {
	case IsNewerLine(line, used):
		return unknownLineWarning(line, used)
	case IsNewerLine(SupportedLines()[0], line):
		return "DevKit supports only Splice " + SupportedLinesText() + ", so a LocalNet on Splice " + line + " may not start"
	}
	return ""
}

func unknownLineWarning(line, used string) string {
	return "DevKit does not know Splice " + line + " yet and uses the settings of Splice " + used + ", so the LocalNet may not start"
}
