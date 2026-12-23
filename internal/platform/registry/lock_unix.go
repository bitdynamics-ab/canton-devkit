//go:build unix

package registry

import (
	"os"
	"syscall"
)

type lockFile struct{ f *os.File }

func openLockFile(path string) (lockFile, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	return lockFile{f}, err
}

func (l lockFile) try(mode lockMode) error {
	how := syscall.LOCK_SH
	if mode == lockExclusive {
		how = syscall.LOCK_EX
	}
	err := syscall.Flock(int(l.f.Fd()), how|syscall.LOCK_NB)
	if err == syscall.EWOULDBLOCK {
		return errLockHeld
	}
	return err
}

func (l lockFile) unlock() { _ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN) }

func (l lockFile) close() { _ = l.f.Close() }
