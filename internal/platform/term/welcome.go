package term

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"
)

type WelcomeScreen struct {
	InstanceName  string
	SpliceVersion string
	Elapsed       time.Duration
	Endpoints     []Endpoint
	StatePath     string
	TryNext       []NextStep
}

type Endpoint struct {
	Category string
	Label    string
	URL      string
	External bool
}

type NextStep struct {
	Label   string
	Command string
}

const canonicalLockup = `            _                          _            _ _    _ _
   ___ __ _ _ __ | |_ ___  _ __        __| | _____   _| | _(_) |_
  / __/ _` + "`" + ` | '_ \| __/ _ \| '_ \ _____ / _` + "`" + ` |/ _ \ \ / / |/ / | __|
 | (_| (_| | | | | || (_) | | | |_____| (_| |  __/\ V /|   <| | |_
  \___\__,_|_| |_|\__\___/|_| |_|      \__,_|\___| \_/ |_|\_\_|\__|`

func (s WelcomeScreen) Render(w io.Writer) {
	if !ShouldColor(w) {
		s.renderPlain(w)
		return
	}
	s.renderRich(w)
}

func (s WelcomeScreen) renderRich(w io.Writer) {
	for _, line := range strings.Split(canonicalLockup, "\n") {
		_, _ = fmt.Fprintln(w, Brandc(line))
	}
	_, _ = fmt.Fprintln(w)

	parts := []string{
		Brandc("✦"),
		Bold(fmt.Sprintf("%q is ready", s.InstanceName)),
	}
	if s.SpliceVersion != "" {
		parts = append(parts, Dimc("·"), Textc("Splice "+s.SpliceVersion))
	}
	if s.Elapsed > 0 {
		parts = append(parts, Dimc("·"), Dimc("ready in "+humanDuration(s.Elapsed)))
	}
	_, _ = fmt.Fprintln(w, "  "+strings.Join(parts, "  "))
	_, _ = fmt.Fprintln(w)

	_, _ = fmt.Fprintln(w,
		"  "+Brandc("→")+"  "+Bold("Open dashboard")+
			"      "+osc8("http://localhost:7777", "http://localhost:7777"))
	_, _ = fmt.Fprintln(w, "     "+Dimc("("+invocation.Name()+" localnet ui)"))
	_, _ = fmt.Fprintln(w)

	s.renderEndpoints(w)

	if len(s.TryNext) > 0 {
		_, _ = fmt.Fprintln(w, "  "+Dimc("── ")+Bold("TRY NEXT")+" "+
			Dimc(strings.Repeat("─", maxTryNextHeaderPad)))
		labelW := 0
		for _, step := range s.TryNext {
			if n := VisibleLen(step.Label); n > labelW {
				labelW = n
			}
		}
		for _, step := range s.TryNext {
			pad := strings.Repeat(" ", labelW-VisibleLen(step.Label))
			_, _ = fmt.Fprintf(w, "  %s%s   %s\n",
				Textc(step.Label), pad, Dimc(step.Command))
		}
		_, _ = fmt.Fprintln(w)
	}

	if s.StatePath != "" {
		_, _ = fmt.Fprintln(w, "  "+Dimc("State: "+s.StatePath))
	}
}

func (s WelcomeScreen) renderEndpoints(w io.Writer) {
	if len(s.Endpoints) == 0 {
		return
	}
	labelW := 0
	for _, e := range s.Endpoints {
		if n := VisibleLen(e.Label); n > labelW {
			labelW = n
		}
	}
	currentCat := ""
	for _, e := range s.Endpoints {
		if e.Category != currentCat {
			if currentCat != "" {
				_, _ = fmt.Fprintln(w)
			}
			currentCat = e.Category
			_, _ = fmt.Fprintln(w, "  "+Dimc("── ")+Bold(e.Category)+" "+
				Dimc(strings.Repeat("─", maxSectionHeaderPad-len(e.Category))))
		}
		pad := strings.Repeat(" ", labelW-VisibleLen(e.Label))
		glyph := "  "
		if e.External {
			glyph = Brandc("↗") + " "
		}
		_, _ = fmt.Fprintf(w, "  %s%s  %s  %s\n",
			Textc(e.Label), pad, glyph, osc8(e.URL, e.URL))
	}
	_, _ = fmt.Fprintln(w)
}

func (s WelcomeScreen) renderPlain(w io.Writer) {
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "=== canton-devkit ===")
	_, _ = fmt.Fprintln(w)
	summary := fmt.Sprintf(`"%s" is ready`, s.InstanceName)
	if s.SpliceVersion != "" {
		summary += " · Splice " + s.SpliceVersion
	}
	if s.Elapsed > 0 {
		summary += " · ready in " + humanDuration(s.Elapsed)
	}
	_, _ = fmt.Fprintln(w, summary)
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Open dashboard: http://localhost:7777")
	_, _ = fmt.Fprintln(w, "                ("+invocation.Name()+" localnet ui)")
	_, _ = fmt.Fprintln(w)
	if len(s.Endpoints) > 0 {
		currentCat := ""
		labelW := 0
		for _, e := range s.Endpoints {
			if n := len(e.Label); n > labelW {
				labelW = n
			}
		}
		for _, e := range s.Endpoints {
			if e.Category != currentCat {
				if currentCat != "" {
					_, _ = fmt.Fprintln(w)
				}
				currentCat = e.Category
				_, _ = fmt.Fprintln(w, "["+e.Category+"]")
			}
			_, _ = fmt.Fprintf(w, "  %-*s  %s\n", labelW, e.Label, e.URL)
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(s.TryNext) > 0 {
		_, _ = fmt.Fprintln(w, "[TRY NEXT]")
		labelW := 0
		for _, step := range s.TryNext {
			if n := len(step.Label); n > labelW {
				labelW = n
			}
		}
		for _, step := range s.TryNext {
			_, _ = fmt.Fprintf(w, "  %-*s   %s\n", labelW, step.Label, step.Command)
		}
		_, _ = fmt.Fprintln(w)
	}
	if s.StatePath != "" {
		_, _ = fmt.Fprintln(w, "State: "+s.StatePath)
	}
}

// osc8 wraps text in an OSC 8 hyperlink escape sequence. Modern
// terminals render this as a clickable link; terminals that don't
// support it print the text verbatim because the escape sequences are
// non-printing bytes, so we emit unconditionally on the rich path.
//
// Spec: https://gist.github.com/egmontkob/eb114294efbcd5adb1944c9f3cb5feda
func osc8(url, text string) string {
	return "\x1b]8;;" + url + "\x07" + text + "\x1b]8;;\x07"
}

func humanDuration(d time.Duration) string {
	if d < time.Second {
		return "<1s"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		m := int(d.Minutes())
		s := int(d.Seconds()) - m*60
		if s == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm %ds", m, s)
	}
	h := int(d.Hours())
	m := int(d.Minutes()) - h*60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

const (
	maxSectionHeaderPad = 68
	maxTryNextHeaderPad = 60
)
