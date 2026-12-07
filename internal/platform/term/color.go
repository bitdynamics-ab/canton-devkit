package term

import "github.com/charmbracelet/lipgloss"

var (
	Background  = lipgloss.Color("#0E1116")
	PanelBg     = lipgloss.Color("#13171E")
	PanelBorder = lipgloss.Color("#1F2630")
	ChromeBg    = lipgloss.Color("#161B22")

	Text  = lipgloss.Color("#D6DAE0")
	Mid   = lipgloss.Color("#8B95A1")
	Dim   = lipgloss.Color("#6B7380")
	Faint = lipgloss.Color("#3B434F")

	Brand     = lipgloss.Color("#5BD7C5")
	BrandSoft = lipgloss.Color("#2A6F66")

	Success = lipgloss.Color("#5EE2A0")
	Warn    = lipgloss.Color("#F5BF55")
	Error   = lipgloss.Color("#F47C7C")
	Info    = lipgloss.Color("#7CB5F7")
	Magenta = lipgloss.Color("#C4A8F5")
	Amber   = lipgloss.Color("#E8A14E")
	Rose    = lipgloss.Color("#F08FB5")
)

var Glyphs = struct {
	Check, Cross, Warn, Arrow, Dot, Pending, Busy string
}{
	Check:   "✓",
	Cross:   "✗",
	Warn:    "!",
	Arrow:   "❯",
	Dot:     "•",
	Pending: "○",
	Busy:    "⠹",
}

var SpinnerFrames = []string{"⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
