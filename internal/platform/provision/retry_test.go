package provision

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestTransient(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{status.Error(codes.Unavailable, "x"), true},
		{fmt.Errorf("wrapped: %w", status.Error(codes.DeadlineExceeded, "x")), true},
		{status.Error(codes.InvalidArgument, "x"), false},
		{status.Error(codes.PermissionDenied, "x"), false},
		{&HTTPError{Status: 429}, true},
		{&HTTPError{Status: 502}, true},
		{&HTTPError{Status: 403}, false},
		{fmt.Errorf("dial: %w", syscall.ECONNREFUSED), true},
		{Pending("not yet"), true},
		{errors.New("boom"), false},
	} {
		if got := transient(tc.err); got != tc.want {
			t.Errorf("transient(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestRetry_StopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := fastRetry.Do(ctx, func(context.Context) error {
		calls++
		cancel()
		return status.Error(codes.Unavailable, "down")
	})
	if calls != 1 || status.Code(err) != codes.Unavailable {
		t.Fatalf("calls %d, err %v", calls, err)
	}
}
