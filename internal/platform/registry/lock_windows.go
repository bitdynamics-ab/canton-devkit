//go:build windows

package registry

import (
	"errors"

	"golang.org/x/sys/windows"
)

// The OS releases the lock byte-range automatically when the handle is
// closed or the process exits, so there is no stale-lock file to recover
// after a crash.
type lockFile struct{ h windows.Handle }

func openLockFile(path string) (lockFile, error) {
	h, err := openLockHandle(path)
	return lockFile{h}, err
}

func (l lockFile) try(mode lockMode) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if mode == lockExclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	var ol windows.Overlapped
	err := windows.LockFileEx(l.h, flags, 0, lockBytesLow, lockBytesHigh, &ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errLockHeld
	}
	return err
}

func (l lockFile) unlock() {
	var ol windows.Overlapped
	_ = windows.UnlockFileEx(l.h, 0, lockBytesLow, lockBytesHigh, &ol)
}

func (l lockFile) close() { _ = windows.CloseHandle(l.h) }

const (
	lockBytesLow  = 1
	lockBytesHigh = 0
)

// openLockHandle opens (creating if needed) the lock file with sharing
// flags that let other processes open the same file — the exclusion is
// enforced by LockFileEx on the byte range, not by the open itself.
func openLockHandle(path string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0)
}
