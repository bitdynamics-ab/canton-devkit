package envkey

import "strings"

func Segment(s string) string {
	return strings.ReplaceAll(strings.ToUpper(s), "-", "_")
}
