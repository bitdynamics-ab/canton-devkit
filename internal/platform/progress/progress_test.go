package progress

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestTextProgress_StartStepOutput(t *testing.T) {
	cases := []struct {
		name   string
		step   Step
		detail string
		want   string
	}{
		{
			name:   "preflight, no detail",
			step:   StepPreflight,
			detail: "",
			want:   "Running preflight checks...\n",
		},
		{
			name:   "feature step, no detail",
			step:   stepShown,
			detail: "",
			want:   "Working in the open...\n",
		},
		{
			name:   "preflight with detail (hypothetical future use)",
			step:   StepPreflight,
			detail: "skipping disk check",
			want:   "Running preflight checks (skipping disk check)...\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errw bytes.Buffer
			p := &TextProgress{OutW: &out, ErrW: &errw}
			p.StartStep(tc.step, tc.detail)
			if got := out.String(); got != tc.want {
				t.Errorf("out = %q, want %q", got, tc.want)
			}
			if errw.Len() != 0 {
				t.Errorf("stderr should be empty, got %q", errw.String())
			}
		})
	}
}

func TestTextProgress_StartStepSilentSteps(t *testing.T) {
	var out, errw bytes.Buffer
	p := &TextProgress{OutW: &out, ErrW: &errw}
	p.StartStep(stepQuiet, "any detail")
	if out.Len() != 0 || errw.Len() != 0 {
		t.Errorf("a step without ShownInText printed out=%q errw=%q", out.String(), errw.String())
	}
}

func TestTextProgress_FailStep(t *testing.T) {
	cases := []struct {
		name    string
		summary string
		cause   error
		want    string
	}{
		{
			name:    "with cause",
			summary: "Failed to start services",
			cause:   errors.New("compose exit 1"),
			want:    "Failed to start services: compose exit 1\n",
		},
		{
			name:    "nil cause",
			summary: "Preflight failed. Address the items above and re-run.",
			cause:   nil,
			want:    "Preflight failed. Address the items above and re-run.\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errw bytes.Buffer
			p := &TextProgress{OutW: &out, ErrW: &errw}
			p.FailStep(stepShown, tc.summary, tc.cause)
			if got := errw.String(); got != tc.want {
				t.Errorf("stderr = %q, want %q", got, tc.want)
			}
			if out.Len() != 0 {
				t.Errorf("stdout should be empty, got %q", out.String())
			}
		})
	}
}

func TestTextProgress_Done(t *testing.T) {
	var out, errw bytes.Buffer
	p := &TextProgress{OutW: &out, ErrW: &errw}
	p.Done(`Canton LocalNet "demo" (Splice 0.4.12) is ready.`)
	want := "\nCanton LocalNet \"demo\" (Splice 0.4.12) is ready.\n\n"
	if got := out.String(); got != want {
		t.Errorf("out = %q, want %q", got, want)
	}
}

func TestTextProgress_DoneEmptyDetailIsNoop(t *testing.T) {
	var out, errw bytes.Buffer
	p := &TextProgress{OutW: &out, ErrW: &errw}
	p.Done("")
	if out.Len() != 0 || errw.Len() != 0 {
		t.Errorf("expected silence; out=%q errw=%q", out.String(), errw.String())
	}
}

func TestTextProgress_WarnPrefix(t *testing.T) {
	var out, errw bytes.Buffer
	p := &TextProgress{OutW: &out, ErrW: &errw}
	p.Warn("using uncurated Splice tag x; not tested by DevKit")
	want := "warning: using uncurated Splice tag x; not tested by DevKit\n"
	if got := errw.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestTextProgress_UpdateAndFinishAreNoops(t *testing.T) {
	var out, errw bytes.Buffer
	p := &TextProgress{OutW: &out, ErrW: &errw}
	p.UpdateStep(stepShown, "11/15 containers up", 71)
	p.FinishStep(stepShown, "all healthy")
	if out.Len() != 0 || errw.Len() != 0 {
		t.Errorf("expected CLI silence on UpdateStep/FinishStep; out=%q errw=%q",
			out.String(), errw.String())
	}
}

func TestTextProgress_OutErrEscapeHatches(t *testing.T) {
	var out, errw bytes.Buffer
	p := &TextProgress{OutW: &out, ErrW: &errw}
	blob := "  HOST            STATUS\n  app-provider    ok\n"
	if _, err := io.WriteString(p.Out(), blob); err != nil {
		t.Fatalf("Out write: %v", err)
	}
	if _, err := io.WriteString(p.Err(), "stderr blob\n"); err != nil {
		t.Fatalf("Err write: %v", err)
	}
	if out.String() != blob {
		t.Errorf("Out round-trip mismatch:\ngot:  %q\nwant: %q", out.String(), blob)
	}
	if errw.String() != "stderr blob\n" {
		t.Errorf("Err round-trip mismatch: %q", errw.String())
	}
}

func TestNopProgress_DoesNothing(t *testing.T) {
	p := NopProgress{}
	p.StartStep(StepPreflight, "x")
	p.UpdateStep(StepPreflight, "x", 50)
	p.FinishStep(StepPreflight, "x")
	p.FailStep(StepPreflight, "x", errors.New("y"))
	p.Warn("x")
	p.Done("x")
	if _, err := io.WriteString(p.Out(), "x"); err != nil {
		t.Errorf("Out should accept writes silently: %v", err)
	}
	if _, err := io.WriteString(p.Err(), "x"); err != nil {
		t.Errorf("Err should accept writes silently: %v", err)
	}
}
