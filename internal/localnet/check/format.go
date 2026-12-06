package check

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/term"
)

const (
	FormatTable = "table"
	FormatJSON  = "json"
)

func Formats() []string { return []string{FormatTable, FormatJSON} }

func Write(w io.Writer, format string, r types.CheckReport) error {
	switch format {
	case FormatTable, "":
		WriteTable(w, r)
		return nil
	case FormatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	return fmt.Errorf("--format must be %s (got %q)", strings.Join(Formats(), " or "), format)
}

func glyph(s types.CheckStatus) string {
	switch s {
	case types.CheckPass:
		return term.Successc("✓")
	case types.CheckFail:
		return term.Errorc("✗")
	case types.CheckWarn:
		return term.Warnc("!")
	}
	return term.Dimc("–")
}

func WriteTable(w io.Writer, r types.CheckReport) {
	width := 0
	for _, res := range r.Results {
		width = max(width, len(res.ID))
	}
	header := r.Target.Name
	if r.SpliceVersion != "" {
		header += " · Splice " + r.SpliceVersion
	}
	_, _ = fmt.Fprintln(w, header)
	for _, res := range r.Results {
		_, _ = fmt.Fprintf(w, "%s %-*s  %s\n", glyph(res.Status), width, res.ID, res.Message)
		if res.Status == types.CheckPass || res.Status == types.CheckSkip {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(res.Detail), "\n") {
			if line != "" {
				_, _ = fmt.Fprintf(w, "    %s\n", line)
			}
		}
		for _, step := range res.Remediation {
			_, _ = fmt.Fprintf(w, "    → %s\n", step)
		}
	}
	s := r.Summary
	_, _ = fmt.Fprintf(w, "%s · %d passed, %d failed, %d warned, %d skipped (%s)\n",
		overallLabel(r.Overall), s.Passed, s.Failed, s.Warned, s.Skipped,
		(time.Duration(r.DurationMS) * time.Millisecond).Round(100*time.Millisecond))
}

func overallLabel(overall string) string {
	switch overall {
	case types.CheckHealthy:
		return term.Successc(overall)
	case types.CheckDegraded:
		return term.Warnc(overall)
	}
	return term.Errorc(overall)
}
