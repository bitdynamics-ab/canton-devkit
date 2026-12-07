package term

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type BoxKind int

const (
	BoxBrand BoxKind = iota
	BoxSuccess
	BoxWarn
	BoxError
	BoxInfo
)

const BoxLeftBorderRune = '┃'

func Box(kind BoxKind, body string) string {
	var accent lipgloss.Color
	switch kind {
	case BoxBrand:
		accent = Brand
	case BoxSuccess:
		accent = Success
	case BoxWarn:
		accent = Warn
	case BoxError:
		accent = Error
	case BoxInfo:
		accent = Info
	default:
		accent = Dim
	}
	style := S().
		BorderStyle(lipgloss.Border{Left: "┃"}).
		BorderLeft(true).
		BorderForeground(accent).
		PaddingLeft(2).
		PaddingRight(0).
		PaddingTop(0).
		PaddingBottom(0)
	return style.Render(strings.TrimRight(body, "\n"))
}
