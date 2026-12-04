package handlers

import (
	"bytes"
	"io"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/ui/stream"
)

type operationProgress struct {
	*progress.SSEProgress
	errw io.Writer
}

func (p operationProgress) Err() io.Writer { return p.errw }

func startOperationProgress(hub *stream.Hub, name string, op types.Operation, errBuf *bytes.Buffer) (localnet.Progress, func()) {
	if hub == nil {
		return localnet.NewOperationTextProgress(io.Discard, errBuf), func() {}
	}
	sse := progress.NewOperation(hub, name, op)
	prog := operationProgress{SSEProgress: sse, errw: io.MultiWriter(errBuf, sse.Err())}
	if jobs.Active(name) {
		return prog, func() {}
	}
	topic := progress.TopicFor(name)
	hub.EnableBuffering(topic, progressBufferCap)
	return prog, func() { hub.ClearBuffer(topic) }
}
