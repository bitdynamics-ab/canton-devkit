package progress

import (
	"bytes"
	"io"
	"regexp"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

type EventSink func(types.ProgressEvent)

type EventProgress struct {
	op       types.Operation
	instance string
	sink     EventSink
	now      func() time.Time

	mu      sync.Mutex
	seq     uint64
	started map[Step]time.Time

	out io.Writer
	err io.Writer
}

func NewEventProgress(op types.Operation, instance string, sink EventSink) *EventProgress {
	p := &EventProgress{
		op:       op,
		instance: instance,
		sink:     sink,
		now:      time.Now,
		started:  map[Step]time.Time{},
	}
	p.out = &eventOutput{p: p, stream: "stdout"}
	p.err = &eventOutput{p: p, stream: "stderr"}
	return p
}

func (p *EventProgress) StartStep(step Step, detail string) {
	p.emit(types.ProgressEvent{Kind: types.ProgressStepStarted, Step: step.Name, Detail: detail}, step, true)
}

func (p *EventProgress) UpdateStep(step Step, detail string, percent int) {
	p.emit(types.ProgressEvent{Kind: types.ProgressStepProgress, Step: step.Name, Detail: detail, Percent: percent}, Step{}, false)
}

func (p *EventProgress) FinishStep(step Step, detail string) {
	p.emit(types.ProgressEvent{Kind: types.ProgressStepFinished, Step: step.Name, Detail: detail}, step, false)
}

func (p *EventProgress) FailStep(step Step, summary string, cause error) {
	ev := types.ProgressEvent{Kind: types.ProgressStepFailed, Step: step.Name, Summary: summary}
	if cause != nil {
		ev.Cause = cause.Error()
		ev.ErrorCode = CodeOf(cause)
	}
	p.emit(ev, step, false)
}

func (p *EventProgress) Warn(message string) {
	p.emit(types.ProgressEvent{Kind: types.ProgressWarn, Message: message}, Step{}, false)
}

func (p *EventProgress) Done(detail string) {
	p.emit(types.ProgressEvent{Kind: types.ProgressDone, Detail: detail}, Step{}, false)
}

func (p *EventProgress) Result(result any) {
	p.emit(types.ProgressEvent{Kind: types.ProgressResult, Result: result}, Step{}, false)
}

func (p *EventProgress) Out() io.Writer { return p.out }

func (p *EventProgress) Err() io.Writer { return p.err }

func (p *EventProgress) emit(ev types.ProgressEvent, timed Step, starting bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if timed != (Step{}) {
		if starting {
			p.started[timed] = now
		} else if at, ok := p.started[timed]; ok {
			ev.ElapsedMs = now.Sub(at).Milliseconds()
			delete(p.started, timed)
		}
	}
	p.seq++
	ev.SchemaVersion = types.SchemaVersion
	ev.Seq = p.seq
	ev.Time = now.UTC().Format(time.RFC3339Nano)
	ev.Operation = p.op
	ev.Instance = p.instance
	p.sink(ev)
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

type eventOutput struct {
	p      *EventProgress
	stream string
}

func (w *eventOutput) Write(b []byte) (int, error) {
	text := bytes.TrimRight(ansiEscape.ReplaceAll(b, nil), "\n")
	if len(text) == 0 {
		return len(b), nil
	}
	w.p.emit(types.ProgressEvent{Kind: types.ProgressOutput, Stream: w.stream, Text: string(text)}, Step{}, false)
	return len(b), nil
}
