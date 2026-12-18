package lifecycle

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"sync/atomic"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TopicFor(name string) string {
	return "instance:" + name
}

type SSEProgress struct {
	hub   *stream.Hub
	topic string

	seq atomic.Uint64

	out *eventWriter
	err *eventWriter
}

func NewSSEProgress(hub *stream.Hub, name string) *SSEProgress {
	p := &SSEProgress{
		hub:   hub,
		topic: TopicFor(name),
	}
	p.out = &eventWriter{p: p, stream: "stdout"}
	p.err = &eventWriter{p: p, stream: "stderr"}
	return p
}

func (p *SSEProgress) publish(payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	p.hub.Publish(stream.Event{
		SchemaVersion: stream.EventSchemaVersion,
		Topic:         p.topic,
		ID:            strconv.FormatUint(p.seq.Add(1), 10),
		Data:          data,
	})
}

type stepPayload struct {
	Kind      string `json:"kind"`
	Step      string `json:"step"`
	Detail    string `json:"detail,omitempty"`
	Percent   int    `json:"percent,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Cause     string `json:"cause,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

type warnPayload struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type donePayload struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
}

type outputPayload struct {
	Kind   string `json:"kind"`
	Stream string `json:"stream"`
	Text   string `json:"text"`
}

func (p *SSEProgress) StartStep(step progress.Step, detail string) {
	p.publish(stepPayload{Kind: "step.started", Step: string(step), Detail: detail})
}

func (p *SSEProgress) UpdateStep(step progress.Step, detail string, percent int) {
	p.publish(stepPayload{
		Kind: "step.progress", Step: string(step), Detail: detail, Percent: percent,
	})
}

func (p *SSEProgress) FinishStep(step progress.Step, detail string) {
	p.publish(stepPayload{Kind: "step.finished", Step: string(step), Detail: detail})
}

func (p *SSEProgress) FailStep(step progress.Step, summary string, cause error) {
	pl := stepPayload{Kind: "step.failed", Step: string(step), Summary: summary}
	if cause != nil {
		pl.Cause = cause.Error()
		pl.ErrorCode = CodeOf(cause)
	}
	p.publish(pl)
}

func (p *SSEProgress) Warn(message string) {
	p.publish(warnPayload{Kind: "warn", Message: message})
}

func (p *SSEProgress) Done(detail string) {
	p.publish(donePayload{Kind: "done", Detail: detail})
}

func (p *SSEProgress) Out() io.Writer { return p.out }

func (p *SSEProgress) Err() io.Writer { return p.err }

type eventWriter struct {
	p      *SSEProgress
	stream string
}

func (w *eventWriter) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	text := bytes.TrimRight(b, "\n")
	if len(text) == 0 {
		return len(b), nil
	}
	w.p.publish(outputPayload{
		Kind:   "output",
		Stream: w.stream,
		Text:   string(text),
	})
	return len(b), nil
}

func PublishCancelled(hub *stream.Hub, name, reason string) {
	payload, _ := json.Marshal(struct {
		Kind   string `json:"kind"`
		Reason string `json:"reason,omitempty"`
	}{Kind: "cancelled", Reason: reason})
	hub.Publish(stream.Event{
		SchemaVersion: stream.EventSchemaVersion,
		Topic:         TopicFor(name),
		Data:          payload,
	})
}
