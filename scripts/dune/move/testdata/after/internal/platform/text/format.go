package text

import "strings"

func Format(name string) string {
	return Pad(strings.TrimSpace(name), 8)
}
