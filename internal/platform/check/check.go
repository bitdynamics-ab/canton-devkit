package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

const DefaultCheckTimeout = 30 * time.Second

type Outcome struct {
	Status      types.CheckStatus
	Message     string
	Detail      string
	Remediation []string
	Evidence    map[string]string
}

func Pass(format string, args ...any) Outcome {
	return Outcome{Status: types.CheckPass, Message: fmt.Sprintf(format, args...)}
}

func Fail(format string, args ...any) Outcome {
	return Outcome{Status: types.CheckFail, Message: fmt.Sprintf(format, args...)}
}

func Warn(format string, args ...any) Outcome {
	return Outcome{Status: types.CheckWarn, Message: fmt.Sprintf(format, args...)}
}

func Skip(format string, args ...any) Outcome {
	return Outcome{Status: types.CheckSkip, Message: fmt.Sprintf(format, args...)}
}

func (o Outcome) WithDetail(detail string) Outcome {
	o.Detail = detail
	return o
}

func (o Outcome) WithRemediation(steps ...string) Outcome {
	o.Remediation = append(o.Remediation, steps...)
	return o
}

func (o Outcome) WithEvidence(key, value string) Outcome {
	if o.Evidence == nil {
		o.Evidence = map[string]string{}
	}
	o.Evidence[key] = value
	return o
}

type Check struct {
	ID    string
	Suite string
	Name  string
	Needs []string
	Run   func(ctx context.Context) Outcome
}

type Request struct {
	Only           []string
	Skip           []string
	StrictBalances bool
	StrictVetting  bool
}

type Options struct {
	Request
	CheckTimeout time.Duration
	Now          func() time.Time
}

type UnknownSelectorError struct {
	Pattern string
}

func (e *UnknownSelectorError) Error() string {
	return fmt.Sprintf("no check matches %q", e.Pattern)
}

var ErrNothingSelected = errors.New("only and skip leave no check to run")

func BadSelection(err error) bool {
	var unknown *UnknownSelectorError
	return errors.Is(err, ErrNothingSelected) || errors.As(err, &unknown)
}

func Match(pattern, id string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(id, prefix)
	}
	return pattern == id || strings.HasPrefix(id, pattern+".")
}

func Select(checks []Check, only, skip []string) ([]Check, error) {
	for _, p := range append(slices.Clone(only), skip...) {
		if !slices.ContainsFunc(checks, func(c Check) bool { return Match(p, c.ID) }) {
			return nil, &UnknownSelectorError{Pattern: p}
		}
	}
	var out []Check
	for _, c := range checks {
		if len(only) > 0 && !slices.ContainsFunc(only, func(p string) bool { return Match(p, c.ID) }) {
			continue
		}
		if slices.ContainsFunc(skip, func(p string) bool { return Match(p, c.ID) }) {
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 && len(only)+len(skip) > 0 {
		return nil, ErrNothingSelected
	}
	return out, nil
}

var lineEndings = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\uFFFE' || r == '\uFFFF' || (unicode.IsControl(r) && r != '\n' && r != '\t') {
			return unicode.ReplacementChar
		}
		return r
	}, strings.ToValidUTF8(lineEndings.Replace(s), string(unicode.ReplacementChar)))
}

func plainTexts(texts []string) []string {
	out := slices.Clone(texts)
	for i, s := range out {
		out[i] = plainText(s)
	}
	return out
}

func Run(ctx context.Context, report types.CheckReport, checks []Check, o Options) (types.CheckReport, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.CheckTimeout == 0 {
		o.CheckTimeout = DefaultCheckTimeout
	}
	selected, err := Select(checks, o.Only, o.Skip)
	if err != nil {
		return report, err
	}
	start := o.Now()
	report.SchemaVersion = types.SchemaVersion
	report.StartedAt = start.UTC().Format(time.RFC3339)
	report.Results = make([]types.CheckResult, 0, len(selected))
	status := map[string]types.CheckStatus{}
	for _, c := range selected {
		began := o.Now()
		out := blocked(c, status)
		if out == nil {
			res := runOne(ctx, c, o.CheckTimeout)
			out = &res
		}
		status[c.ID] = out.Status
		report.Results = append(report.Results, types.CheckResult{
			ID:          c.ID,
			Suite:       c.Suite,
			Name:        c.Name,
			Status:      out.Status,
			DurationMS:  o.Now().Sub(began).Milliseconds(),
			Message:     plainText(out.Message),
			Detail:      plainText(out.Detail),
			Remediation: plainTexts(out.Remediation),
			Evidence:    out.Evidence,
		})
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
	}
	report.DurationMS = o.Now().Sub(start).Milliseconds()
	report.Summary, report.Overall = Summarize(report.Results)
	return report, nil
}

func blocked(c Check, status map[string]types.CheckStatus) *Outcome {
	for _, need := range c.Needs {
		if s, ran := status[need]; ran && s != types.CheckPass && s != types.CheckWarn {
			out := Skip("skipped because %s did not pass", need)
			return &out
		}
	}
	return nil
}

func runOne(ctx context.Context, c Check, timeout time.Duration) (out Outcome) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			out = Fail("the check crashed: %v", r)
		}
	}()
	out = c.Run(ctx)
	if out.Status == "" {
		out.Status = types.CheckFail
	}
	return out
}

func Summarize(results []types.CheckResult) (types.CheckSummary, string) {
	var s types.CheckSummary
	for _, r := range results {
		switch r.Status {
		case types.CheckPass:
			s.Passed++
		case types.CheckFail:
			s.Failed++
		case types.CheckWarn:
			s.Warned++
		case types.CheckSkip:
			s.Skipped++
		}
	}
	switch {
	case s.Failed > 0:
		return s, types.CheckUnhealthy
	case s.Warned > 0:
		return s, types.CheckDegraded
	}
	return s, types.CheckHealthy
}

func Failed(r types.CheckReport, strict bool) bool {
	return r.Summary.Failed > 0 || (strict && r.Summary.Warned > 0)
}
