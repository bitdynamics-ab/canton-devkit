package term

import "strings"

type Column struct {
	Label string
	Width int
	Align string
}

func Table(cols []Column, rows [][]string) string {
	widths := make([]int, len(cols))
	for i, c := range cols {
		if c.Width > 0 {
			widths[i] = c.Width
			continue
		}
		widths[i] = VisibleLen(c.Label)
	}
	for _, row := range rows {
		for i := range cols {
			if cols[i].Width > 0 {
				continue
			}
			if i >= len(row) {
				continue
			}
			if n := VisibleLen(row[i]); n > widths[i] {
				widths[i] = n
			}
		}
	}

	var b strings.Builder
	headStyle := S().Foreground(Brand).Bold(true)
	for i, c := range cols {
		if i > 0 {
			b.WriteString("  ")
		}
		b.WriteString(headStyle.Render(padCell(strings.ToUpper(c.Label), widths[i], c.Align)))
	}
	b.WriteString("\n")
	total := 0
	for i, w := range widths {
		if i > 0 {
			total += 2
		}
		total += w
	}
	if total > 0 {
		b.WriteString(Faintc(strings.Repeat("─", total)))
		b.WriteString("\n")
	}
	for r, row := range rows {
		for i := range cols {
			if i > 0 {
				b.WriteString("  ")
			}
			cell := ""
			if i < len(row) {
				cell = row[i]
			}
			b.WriteString(padCell(cell, widths[i], cols[i].Align))
		}
		if r < len(rows)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func padCell(s string, w int, align string) string {
	pad := w - VisibleLen(s)
	if pad <= 0 {
		return s
	}
	if align == "right" {
		return strings.Repeat(" ", pad) + s
	}
	return s + strings.Repeat(" ", pad)
}

func VisibleLen(s string) int {
	const (
		stOut int = iota
		stAfterEsc
		stInCSI
	)
	n, st := 0, stOut
	for _, r := range s {
		switch st {
		case stOut:
			if r == 0x1b {
				st = stAfterEsc
				continue
			}
			n++
		case stAfterEsc:
			if r == '[' {
				st = stInCSI
			} else {
				st = stOut
				n++
			}
		case stInCSI:
			// Final byte is 0x40-0x7e. Parameter bytes 0x30-0x3f
			// and intermediates 0x20-0x2f are consumed silently.
			if r >= '@' && r <= '~' {
				st = stOut
			}
		}
	}
	return n
}
