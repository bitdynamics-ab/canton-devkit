package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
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

var DefaultRetry = RetryPolicy{Initial: 500 * time.Millisecond, Max: 5 * time.Second, Budget: 3 * time.Minute, Call: 30 * time.Second}

type pendingError struct{ reason string }

func (e *pendingError) Error() string { return e.reason }

func Pending(format string, args ...any) error {
	return &pendingError{reason: fmt.Sprintf(format, args...)}
}

type HTTPError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	return strings.TrimSuffix(fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Body), ": ")
}

var transientCodes = []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted}

var transientStatuses = []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}

func transient(err error) bool {
	var pending *pendingError
	var refused *HTTPError
	var dial *net.OpError
	switch {
	case errors.As(err, &refused):
		return slices.Contains(transientStatuses, refused.Status)
	case errors.As(err, &pending), errors.As(err, &dial):
		return true
	}
	return slices.Contains(transientCodes, status.Code(err)) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (p RetryPolicy) Do(ctx context.Context, op func(context.Context) error) error {
	deadline := time.Now().Add(p.Budget)
	for delay := p.Initial; ; delay = min(delay*2, p.Max) {
		call, cancel := context.WithTimeout(ctx, p.Call)
		err := op(call)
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
	}
}
