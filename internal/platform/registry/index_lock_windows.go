//go:build windows

package registry

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func withIndexLock(fn func() error) error {
	if err := os.MkdirAll(Root(), 0o755); err != nil {
		return fmt.Errorf("mkdir registry root: %w", err)
	}
	path := filepath.Join(Root(), ".index.lock")

	h, err := openLockHandle(path)
	if err != nil {
		return fmt.Errorf("open index lock: %w", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var ol windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK,
		0, lockBytesLow, lockBytesHigh, &ol); err != nil {
		return fmt.Errorf("lock index: %w", err)
	}
	defer func() {
		var ol windows.Overlapped
		_ = windows.UnlockFileEx(h, 0, lockBytesLow, lockBytesHigh, &ol)
	}()

	return fn()
}
