package check

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

const (
	FormatTable  = "table"
	FormatJSON   = "json"
	FormatJUnit  = "junit"
	FormatGitHub = "github"
)

func Formats() []string { return []string{FormatTable, FormatJSON, FormatJUnit, FormatGitHub} }

type Output struct {
	Title   string
	Strict  bool
	Summary io.Writer
}

func Write(w io.Writer, format string, r types.CheckReport, o Output) error {
	switch format {
	case FormatTable, "":
		WriteTable(w, r)
		return nil
	case FormatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	case FormatJUnit:
		return WriteJUnit(w, r, o)
	case FormatGitHub:
		return WriteGitHub(w, r, o)
	}
	return fmt.Errorf("--format must be one of %s (got %q)", strings.Join(Formats(), ","), format)
}

func failing(res types.CheckResult, strict bool) bool {
	return res.Status == types.CheckFail || (strict && res.Status == types.CheckWarn)
}

func explanation(res types.CheckResult) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(res.Detail), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	for _, step := range res.Remediation {
		lines = append(lines, "→ "+step)
	}
	return lines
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
		for _, line := range explanation(res) {
			_, _ = fmt.Fprintf(w, "    %s\n", line)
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
