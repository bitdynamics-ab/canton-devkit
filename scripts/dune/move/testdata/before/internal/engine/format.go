package engine

import (
	"strings"

	"example.com/fixture/internal/platform/text"
)

func Format(name string) string {
	return text.Pad(strings.TrimSpace(name), 8)
}
