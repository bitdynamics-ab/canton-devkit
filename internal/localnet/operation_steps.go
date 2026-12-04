package localnet

import "fmt"

type OperationSteps struct {
	prog   Progress
	active Step
}

func NewOperationSteps(prog Progress) *OperationSteps {
	return &OperationSteps{prog: prog}
}

func (s *OperationSteps) Start(step Step, detail string) {
	s.Finish("")
	s.active = step
	s.prog.StartStep(step, detail)
}

func (s *OperationSteps) Finish(detail string) {
	if s.active == "" {
		return
	}
	s.prog.FinishStep(s.active, detail)
	s.active = ""
}

func (s *OperationSteps) Fail(summary string, cause error) {
	if summary == "" {
		summary = labelFor(s.active) + " failed"
	}
	s.prog.FailStep(s.active, summary, cause)
	s.active = ""
}

func (s *OperationSteps) Exit(code int, err error) int {
	_, _ = fmt.Fprintln(s.prog.Err(), err)
	s.Fail("", err)
	return code
}

func (s *OperationSteps) Exitf(code int, format string, args ...any) int {
	return s.Exit(code, fmt.Errorf(format, args...))
}

func (s *OperationSteps) Done(detail string) {
	s.Finish("")
	s.prog.Done(detail)
}
