package lifecycle

import (
	"bytes"
	"strings"
	"testing"
)

func styledProgress(out, err *bytes.Buffer) *TextProgress {
	return &TextProgress{OutW: out, ErrW: err, tty: true}
}

func TestTextProgress_StartStep_Styled_RendersSection(t *testing.T) {
	var out, errw bytes.Buffer
	p := styledProgress(&out, &errw)
	p.StartStep(StepPreflight, "")

	got := out.String()
	if !strings.Contains(got, "RUNNING PREFLIGHT CHECKS") {
		t.Errorf("styled StartStep missing uppercase section title; got:\n%s", got)
	}
	if !strings.Contains(got, "─") {
		t.Errorf("styled StartStep missing Section underline separator; got:\n%s", got)
	}
}

func TestTextProgress_StartStep_Styled_NonVisibleSteps_NoEmit(t *testing.T) {
	silent := []Step{
		StepResolveVersion, StepAcquireLock, StepFetchSplice,
		StepPersistState, StepCaptureJWTs,
	}
	for _, s := range silent {
		t.Run(string(s), func(t *testing.T) {
			var out, errw bytes.Buffer
			p := styledProgress(&out, &errw)
			p.StartStep(s, "")
			if got := out.String(); got != "" {
				t.Errorf("silent step %s emitted output in TTY mode:\n%s",
					s, got)
			}
		})
	}
}

func TestTextProgress_Done_Styled_RendersBox(t *testing.T) {
	var out, errw bytes.Buffer
	p := styledProgress(&out, &errw)
	p.Done(`Canton LocalNet "demo" (Splice 0.6.4) is ready.`)

	got := out.String()
	for _, want := range []string{
		"✦",
		`Canton LocalNet "demo" (Splice 0.6.4)`,
		"is ready",
		"localnet env",
		"localnet ui",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("styled Done missing %q; got:\n%s", want, got)
		}
	}
}

func TestTextProgress_Done_Styled_EmptyDetailNoop(t *testing.T) {
	var out, errw bytes.Buffer
	p := styledProgress(&out, &errw)
	p.Done("")
	if got := out.String(); got != "" {
		t.Errorf("styled Done(\"\") emitted output:\n%s", got)
	}
}

func TestTextProgress_NoTTY_BytesMatchPlain(t *testing.T) {
	var bufLit, bufCtor bytes.Buffer
	pLit := &TextProgress{OutW: &bufLit, ErrW: &bufLit}
	pCtor := NewTextProgress(&bufCtor, &bufCtor)
	pLit.StartStep(StepPreflight, "")
	pCtor.StartStep(StepPreflight, "")
	if bufLit.String() != bufCtor.String() {
		t.Errorf("NewTextProgress on a bytes.Buffer must match the literal-struct path\n  literal: %q\n  ctor:    %q",
			bufLit.String(), bufCtor.String())
	}
	if !strings.HasPrefix(bufLit.String(), "Running preflight checks") {
		t.Errorf("non-TTY StartStep didn't emit plain text; got %q", bufLit.String())
	}
}
