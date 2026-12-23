package progress

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/ghworkflow"
	"github.com/spf13/cobra"
)

const (
	ProgressModeText   = "text"
	ProgressModeJSON   = "json"
	ProgressModeGitHub = "github"
)

type ResultReporter interface {
	Result(result any)
}

type SecretMasker interface {
	Mask(secret string)
}

func ValidateProgressMode(mode string) error {
	switch mode {
	case ProgressModeText, ProgressModeJSON, ProgressModeGitHub:
		return nil
	}
	return fmt.Errorf("--progress must be one of text,json,github (got %q)", mode)
}

func NewProgress(mode string, op types.Operation, instance string, out, errw io.Writer) Progress {
	switch mode {
	case ProgressModeJSON:
		return NewJSONProgress(op, instance, out)
	case ProgressModeGitHub:
		return NewGitHubProgress(out, errw)
	}
	if op == types.OperationUp || op == types.OperationApply {
		return NewTextProgress(out, errw)
	}
	return NewOperationTextProgress(out, errw)
}

func NewJSONProgress(op types.Operation, instance string, w io.Writer) *EventProgress {
	enc := json.NewEncoder(w)
	return NewEventProgress(op, instance, func(ev types.ProgressEvent) {
		_ = enc.Encode(ev)
	})
}

type OperationTextProgress struct {
	OutW io.Writer
	ErrW io.Writer
}

func NewOperationTextProgress(out, errw io.Writer) OperationTextProgress {
	return OperationTextProgress{OutW: out, ErrW: errw}
}

func (OperationTextProgress) StartStep(Step, string)       {}
func (OperationTextProgress) UpdateStep(Step, string, int) {}
func (OperationTextProgress) FinishStep(Step, string)      {}
func (OperationTextProgress) FailStep(Step, string, error) {}
func (OperationTextProgress) Warn(string)                  {}
func (OperationTextProgress) Done(string)                  {}
func (p OperationTextProgress) Out() io.Writer             { return p.OutW }
func (p OperationTextProgress) Err() io.Writer             { return p.ErrW }

type GitHubProgress struct {
	OutW io.Writer
	ErrW io.Writer

	mu   sync.Mutex
	open Step
}

func NewGitHubProgress(out, errw io.Writer) *GitHubProgress {
	return &GitHubProgress{OutW: out, ErrW: errw}
}

func (g *GitHubProgress) StartStep(step Step, detail string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closeGroup()
	title := labelFor(step)
	if detail != "" {
		title += " (" + detail + ")"
	}
	_, _ = fmt.Fprintf(g.OutW, "::group::%s\n", ghworkflow.Data(title))
	g.open = step
}

func (g *GitHubProgress) UpdateStep(Step, string, int) {}

func (g *GitHubProgress) FinishStep(step Step, _ string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open == step {
		g.closeGroup()
	}
}

func (g *GitHubProgress) FailStep(step Step, summary string, cause error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closeGroup()
	message := summary
	if cause != nil {
		message += ": " + cause.Error()
	}
	_, _ = fmt.Fprintf(g.OutW, "::error title=%s::%s\n", ghworkflow.Property(labelFor(step)), ghworkflow.Data(message))
}

func (g *GitHubProgress) Warn(message string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, _ = fmt.Fprintf(g.OutW, "::warning::%s\n", ghworkflow.Data(message))
}

func (g *GitHubProgress) Done(detail string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closeGroup()
	if detail != "" {
		_, _ = fmt.Fprintln(g.OutW, detail)
	}
}

func (g *GitHubProgress) Mask(secret string) {
	if secret == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	_, _ = fmt.Fprintf(g.OutW, "::add-mask::%s\n", ghworkflow.Data(secret))
}

func (g *GitHubProgress) Out() io.Writer { return g.OutW }

func (g *GitHubProgress) Err() io.Writer { return g.ErrW }

func (g *GitHubProgress) closeGroup() {
	if g.open == "" {
		return
	}
	_, _ = fmt.Fprintln(g.OutW, "::endgroup::")
	g.open = ""
}

func AddFlag(cmd *cobra.Command, mode *string) {
	cmd.Flags().StringVar(mode, "progress", ProgressModeText,
		"Progress output: text, json (one JSON event per line on stdout) or github (GitHub Actions log groups and annotations).")
}
