package engine

import (
	"example.com/fixture/internal/platform/term"
	"example.com/fixture/internal/platform/text"
)

const Limit = 3

func Run(name string) string {
	return term.Bold(text.Format(name))
}
