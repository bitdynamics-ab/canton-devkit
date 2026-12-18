//go:build unix

package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func lockSharedStack() (release func(), err error) {
	if err := os.MkdirAll(SharedObservabilityRoot(), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir shared observability root: %w", err)
	}
	path := filepath.Join(SharedObservabilityRoot(), ".lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open shared stack lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("flock shared stack lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
