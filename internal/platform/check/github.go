package check

import (
	"crypto/rand"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/ghworkflow"
)

var markdownCell = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "|", "\\|", "\n", "<br>")

func WriteGitHub(w io.Writer, r types.CheckReport, o Output) error {
	resume := rand.Text()
	_, _ = fmt.Fprintf(w, "::stop-commands::%s\n", resume)
	WriteTable(w, r)
	_, _ = fmt.Fprintf(w, "::%s::\n", resume)
	for _, res := range r.Results {
		command := ""
		switch {
		case failing(res, o.Strict):
			command = "error"
		case res.Status == types.CheckWarn:
			command = "warning"
		default:
			continue
		}
		message := strings.Join(append([]string{res.Message}, explanation(res)...), "\n")
		if _, err := fmt.Fprintf(w, "::%s title=%s::%s\n", command, ghworkflow.Property(res.ID), ghworkflow.Data(message)); err != nil {
			return err
		}
	}
	if o.Summary == nil {
		return nil
	}
	return writeMarkdown(o.Summary, r, o)
}

func writeMarkdown(w io.Writer, r types.CheckReport, o Output) error {
	var b strings.Builder
	heading := o.Title + " · " + r.Target.Name
	if r.SpliceVersion != "" {
		heading += " · Splice " + r.SpliceVersion
	}
	s := r.Summary
	fmt.Fprintf(&b, "### %s\n\n**%s** · %d passed, %d failed, %d warned, %d skipped (%s)\n\n",
		markdownCell.Replace(heading), r.Overall, s.Passed, s.Failed, s.Warned, s.Skipped,
		(time.Duration(r.DurationMS) * time.Millisecond).Round(100*time.Millisecond))
	b.WriteString("| Result | Check | Message |\n| --- | --- | --- |\n")
	for _, res := range r.Results {
		status := string(res.Status)
		if failing(res, o.Strict) {
			status = string(types.CheckFail)
		}
		text := res.Message
		if res.Status != types.CheckPass && res.Status != types.CheckSkip {
			text = strings.Join(append([]string{text}, explanation(res)...), "\n")
		}
		id := strings.ReplaceAll(markdownCell.Replace(res.ID), "`", "&#96;")
		fmt.Fprintf(&b, "| %s | <code>%s</code> | %s |\n", status, id, markdownCell.Replace(text))
	}
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}
