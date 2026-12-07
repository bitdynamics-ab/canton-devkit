package term

import (
	"io"
	"os"
	"sync"

	"github.com/charmbracelet/lipgloss"
	isatty "github.com/mattn/go-isatty"
)

var (
	rendererMu sync.RWMutex
	renderer   = lipgloss.DefaultRenderer()
)

func SetRenderer(r *lipgloss.Renderer) {
	rendererMu.Lock()
	defer rendererMu.Unlock()
	renderer = r
}

func R() *lipgloss.Renderer {
	rendererMu.RLock()
	defer rendererMu.RUnlock()
	return renderer
}

func ShouldColor(w io.Writer) bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if _, ok := os.LookupEnv("CANTON_DEVKIT_NO_COLOR"); ok {
		return false
	}
	return IsTerminal(w)
}

func IsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	return isTTY(f)
}

func CanPrompt(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return true
	}
	return isTTY(f)
}

func isTTY(f *os.File) bool {
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

func S() lipgloss.Style { return R().NewStyle() }

func Brandc(s string) string   { return S().Foreground(Brand).Render(s) }
func Dimc(s string) string     { return S().Foreground(Dim).Render(s) }
func Faintc(s string) string   { return S().Foreground(Faint).Render(s) }
func Textc(s string) string    { return S().Foreground(Text).Render(s) }
func Successc(s string) string { return S().Foreground(Success).Render(s) }
func Warnc(s string) string    { return S().Foreground(Warn).Render(s) }
func Errorc(s string) string   { return S().Foreground(Error).Render(s) }
func Infoc(s string) string    { return S().Foreground(Info).Render(s) }
func Magentac(s string) string { return S().Foreground(Magenta).Render(s) }
func Amberc(s string) string   { return S().Foreground(Amber).Render(s) }
func Rosec(s string) string    { return S().Foreground(Rose).Render(s) }

func Bold(s string) string {
	return S().Bold(true).Foreground(lipgloss.Color("#EEF1F4")).Render(s)
}
