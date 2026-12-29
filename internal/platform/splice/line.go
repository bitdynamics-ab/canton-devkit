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

func UnknownLineWarning(line, used string) string {
	return "DevKit does not know Splice " + line + " yet and uses the settings of Splice " + used + ", so the LocalNet may not start"
}
