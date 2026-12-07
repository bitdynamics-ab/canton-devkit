package engine

import "example.com/fixture/internal/ui/term"

const Limit = 3

func Run(name string) string {
	return term.Bold(Format(name))
}
