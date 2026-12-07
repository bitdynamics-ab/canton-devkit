package term

import (
	"fmt"
	"strings"
)

func Section(title, right, children string, width int) string {
	var head strings.Builder
	head.WriteString(S().
		Foreground(Brand).
		Bold(true).
		Render(strings.ToUpper(title)))
	if right != "" {
		head.WriteString("  ")
		head.WriteString(Dimc(right))
	}
	if width == 0 {
		width = VisibleLen(title) + len(right) + 4
		if width > 80 {
			width = 80
		}
		if width < 20 {
			width = 20
		}
	}
	sep := S().Foreground(Faint).Render(strings.Repeat("─", width))
	return fmt.Sprintf("%s\n%s\n%s", head.String(), sep, indent(children, 2))
}

func indent(s string, n int) string {
	if s == "" {
		return ""
	}
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l == "" {
			continue
		}
		lines[i] = pad + l
	}
	return strings.Join(lines, "\n")
}
