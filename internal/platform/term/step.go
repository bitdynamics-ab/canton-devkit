package term

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

type StepKind int

const (
	StepCheck StepKind = iota
	StepCross
	StepWarn
	StepPending
	StepBusy
)

func Step(kind StepKind, label, detail, elapsed string) string {
	var icon string
	switch kind {
	case StepCheck:
		icon = Successc(Glyphs.Check)
	case StepCross:
		icon = Errorc(Glyphs.Cross)
	case StepWarn:
		icon = Warnc(Glyphs.Warn)
	case StepPending:
		icon = Dimc(Glyphs.Pending)
	case StepBusy:
		icon = Brandc(Glyphs.Busy)
	default:
		icon = " "
	}
	var b strings.Builder
	fmt.Fprintf(&b, " %s  %s", icon, Textc(label))
	if detail != "" {
		fmt.Fprintf(&b, "  %s", Dimc(detail))
	}
	if elapsed != "" {
		fmt.Fprintf(&b, "  %s", Faintc(elapsed))
	}
	return b.String()
}

func KV(key string, value string, keyWidth int) string {
	if keyWidth <= 0 {
		keyWidth = 14
	}
	k := key
	if w := utf8.RuneCountInString(k); w < keyWidth {
		k = k + strings.Repeat(" ", keyWidth-w)
	}
	return Dimc(k) + "  " + Textc(value)
}

func Prompt(user, host, dir, cmd string) string {
	if user == "" {
		user = "dev"
	}
	if host == "" {
		host = "devnet"
	}
	if dir == "" {
		dir = "~/canton-app"
	}
	return fmt.Sprintf("%s%s%s%s%s %s %s",
		Successc(user),
		Dimc("@"),
		Infoc(host),
		Dimc(":"),
		Magentac(dir),
		Dimc("❯"),
		Textc(cmd),
	)
}
