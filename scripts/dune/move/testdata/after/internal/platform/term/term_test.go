package term_test

import (
	"testing"

	"example.com/fixture/internal/platform/term"
)

func TestBold(t *testing.T) {
	if got := term.Bold("x"); got != "\x1b[1mx\x1b[0m" {
		t.Fatalf("Bold = %q", got)
	}
}
