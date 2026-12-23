package progress

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TopicFor(name string) string {
	return "instance:" + name
}

type SSEProgress struct {
	*EventProgress
}

func NewSSEProgress(hub *stream.Hub, name string, op types.Operation) *SSEProgress {
	topic := TopicFor(name)
	return &SSEProgress{EventProgress: NewEventProgress(op, name, func(ev types.ProgressEvent) {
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

const (
	BufferCap      = 128
	EndedBufferTTL = time.Minute
)

type operationProgress struct {
	*SSEProgress
	errw io.Writer
}

func (p operationProgress) Err() io.Writer { return p.errw }

func StartOperation(hub *stream.Hub, name string, op types.Operation, errBuf *bytes.Buffer, jobActive bool) (Progress, func()) {
	if hub == nil {
		return NewOperationTextProgress(io.Discard, errBuf), func() {}
	}
	sse := NewSSEProgress(hub, name, op)
	prog := operationProgress{SSEProgress: sse, errw: io.MultiWriter(errBuf, sse.Err())}
	if jobActive {
		return prog, func() {}
	}
	topic := TopicFor(name)
	hub.EnableBuffering(topic, BufferCap)
	return prog, func() { hub.ClearBuffer(topic) }
}
