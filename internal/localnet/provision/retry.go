package provision

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type RetryPolicy struct {
	Initial time.Duration
	Max     time.Duration
	Budget  time.Duration
	Call    time.Duration
}

var DefaultRetry = RetryPolicy{Initial: time.Second, Max: 10 * time.Second, Budget: 5 * time.Minute, Call: 30 * time.Second}

type HTTPError struct {
	Method string
	URL    string
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("%s %s: HTTP %d", e.Method, e.URL, e.Status)
	}
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.URL, e.Status, e.Body)
}

type pendingError struct{ reason string }

func (e *pendingError) Error() string { return e.reason }

func pending(format string, args ...any) error {
	return &pendingError{reason: fmt.Sprintf(format, args...)}
}

func transient(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted:
		return true
	}
	var p *pendingError
	var h *HTTPError
	var op *net.OpError
	switch {
	case errors.As(err, &p):
		return true
	case errors.As(err, &h):
		switch h.Status {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	case errors.As(err, &op), errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func (p RetryPolicy) Do(ctx context.Context, op func(context.Context) error) error {
	deadline := time.Now().Add(p.Budget)
	delay := p.Initial
	for {
		callCtx, cancel := context.WithTimeout(ctx, p.Call)
		err := op(callCtx)
		cancel()
		if err == nil || ctx.Err() != nil || !transient(err) {
			return err
		}
		if time.Now().Add(delay).After(deadline) {
			return fmt.Errorf("gave up after %s: %w", p.Budget, err)
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay = min(delay*2, p.Max)
	}
}
