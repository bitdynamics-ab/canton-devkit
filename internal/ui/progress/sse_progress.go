// Package progress provides the SSE-backed implementation of
// internal/localnet.Progress. It lives in its own package so the
// dependency direction stays one-way: localnet must not import the
// UI's stream hub, and stream stays generic pub/sub with no
// localnet awareness.
package progress

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/stream"
)

// TopicFor returns the SSE topic (`instance:<name>`) an instance's
// progress events are published on. Kept as a function so publisher
// and subscriber can never drift on the format.
func TopicFor(name string) string {
	return "instance:" + name
}

type SSEProgress struct {
	*localnet.EventProgress
}

func New(hub *stream.Hub, name string) *SSEProgress {
	return NewOperation(hub, name, types.OperationUp)
}

func NewOperation(hub *stream.Hub, name string, op types.Operation) *SSEProgress {
	topic := TopicFor(name)
	return &SSEProgress{EventProgress: localnet.NewEventProgress(op, name, func(ev types.ProgressEvent) {
		publish(hub, topic, ev)
	})}
}

func publish(hub *stream.Hub, topic string, ev types.ProgressEvent) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	id := ""
	if ev.Seq > 0 {
		id = strconv.FormatUint(ev.Seq, 10)
	}
	hub.Publish(stream.Event{
		SchemaVersion: stream.EventSchemaVersion,
		Topic:         topic,
		ID:            id,
		Data:          data,
	})
}

// PublishCancelled emits a synthetic kind=cancelled marker on a
// per-instance topic. The DELETE /api/instances/{name}/up handler
// calls it BEFORE cancelling the in-flight goroutine's context, so
// the SSE consumer sees the user-initiated cancellation ahead of
// the step.failed events that follow when RunUp notices ctx.Err(),
// and can render "cancelled" UX instead of a generic failure.
//
// reason is surfaced verbatim. No event ID — it's a one-shot
// synthetic that consumers don't gap-detect on; the hub still
// buffers it if the topic has buffering enabled.
func PublishCancelled(hub *stream.Hub, name, reason string) {
	publish(hub, TopicFor(name), types.ProgressEvent{
		SchemaVersion: types.SchemaVersion,
		Time:          time.Now().UTC().Format(time.RFC3339Nano),
		Operation:     types.OperationUp,
		Instance:      name,
		Kind:          types.ProgressCancelled,
		Reason:        reason,
	})
}
