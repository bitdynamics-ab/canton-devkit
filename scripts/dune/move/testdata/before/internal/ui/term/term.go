package term

import "example.com/fixture/internal/ui/term/ansi"

func Bold(s string) string {
	return ansi.Bold + s + ansi.Reset
}
