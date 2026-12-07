package ledger

import (
	"context"
	"errors"
	"io"
)

type StreamItem[T any] struct {
	Value T
	Err   error
}

type streamReceiver[T any] interface {
	Recv() (T, error)
}

const streamBufferSize = 32

func pumpStream[Resp any](
	ctx context.Context,
	open func(context.Context) (streamReceiver[Resp], error),
) (<-chan StreamItem[Resp], error) {
	stream, err := open(ctx)
	if err != nil {
		return nil, err
	}

	out := make(chan StreamItem[Resp], streamBufferSize)
	go func() {
		defer close(out)
		for {
			resp, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				select {
				case out <- StreamItem[Resp]{Err: err}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case out <- StreamItem[Resp]{Value: resp}:
			case <-ctx.Done():
				cause := context.Cause(ctx)
				if cause == nil {
					cause = ctx.Err()
				}
				select {
				case out <- StreamItem[Resp]{Err: cause}:
				default:
				}
				return
			}
		}
	}()
	return out, nil
}
