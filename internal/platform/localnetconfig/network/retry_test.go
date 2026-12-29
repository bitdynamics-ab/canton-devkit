package network

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

var testPolicy = RetryPolicy{Initial: time.Millisecond, Max: 2 * time.Millisecond, Budget: 50 * time.Millisecond, Call: 10 * time.Millisecond}

func TestRetryPolicy_RetriesUntilItWorks(t *testing.T) {
	calls := 0
	err := testPolicy.Do(context.Background(), func(context.Context) error {
		if calls++; calls < 3 {
			return Pending("not yet")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Errorf("err = %v after %d calls", err, calls)
	}
}

func TestRetryPolicy_StopsAtAnUnknownError(t *testing.T) {
	calls := 0
	failure := errors.New("refused")
	err := testPolicy.Do(context.Background(), func(context.Context) error {
		calls++
		return failure
	})
	if err != failure || calls != 1 {
		t.Errorf("err = %v after %d calls", err, calls)
	}
}

func TestRetryPolicy_GivesUpWhenItsTimeIsOver(t *testing.T) {
	calls := 0
	err := testPolicy.Do(context.Background(), func(context.Context) error {
		calls++
		return Pending("not yet")
	})
	if err == nil || !strings.Contains(err.Error(), "gave up after 50ms: not yet") || calls < 2 {
		t.Errorf("err = %v after %d calls", err, calls)
	}
}

func TestRetryPolicy_EndsACallThatHangs(t *testing.T) {
	calls := 0
	err := testPolicy.Do(context.Background(), func(ctx context.Context) error {
		if calls++; calls > 1 {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil || calls != 2 {
		t.Errorf("err = %v after %d calls", err, calls)
	}
}

func TestRetryPolicy_StopsWhenInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	policy := RetryPolicy{Initial: time.Hour, Max: time.Hour, Budget: 2 * time.Hour, Call: time.Hour}
	calls := 0
	err := policy.Do(ctx, func(context.Context) error {
		calls++
		time.AfterFunc(5*time.Millisecond, cancel)
		return Pending("not yet")
	})
	if err == nil || ctx.Err() == nil || calls != 1 {
		t.Errorf("err = %v after %d calls", err, calls)
	}
}
