//go:build unix

package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const sharedLockPollInterval = 100 * time.Millisecond

func lockSharedStack(ctx context.Context) (release func(), err error) {
	if err := os.MkdirAll(SharedObservabilityRoot(), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir shared observability root: %w", err)
	}
	path := filepath.Join(SharedObservabilityRoot(), ".lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open shared stack lock %s: %w", path, err)
	}
	ctx, cancel := context.WithTimeoutCause(ctx, sharedLockTimeout, errSharedStackBusy)
	defer cancel()
	if err := pollFlock(ctx, f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("flock shared stack lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func pollFlock(ctx context.Context, f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(sharedLockPollInterval):
		}
	}
}
