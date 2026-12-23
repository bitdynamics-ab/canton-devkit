package registry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type lockMode int

const (
	lockShared lockMode = iota
	lockExclusive
)

const (
	probeTries = 50
	probePause = 5 * time.Millisecond
)

var errLockHeld = errors.New("the lock is held")

func Lock(name string) (release func(), err error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	path := LockPathFor(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("mkdir for lock: %w", err)
	}
	l, err := openLockFile(path)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", path, err)
	}
	if err := l.lockPastProbes(); err != nil {
		l.close()
		if errors.Is(err, errLockHeld) {
			return nil, fmt.Errorf("instance %q is %w (another canton-devkit op holds the lock at %s)",
				name, ErrBusy, path)
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() {
		l.unlock()
		l.close()
	}, nil
}

func Held(name string) bool {
	if ValidateName(name) != nil {
		return false
	}
	l, err := openLockFile(LockPathFor(name))
	if err != nil {
		return false
	}
	defer l.close()
	if err := l.try(lockShared); err != nil {
		return errors.Is(err, errLockHeld)
	}
	l.unlock()
	return false
}

func (l lockFile) lockPastProbes() error {
	for range probeTries {
		if err := l.try(lockExclusive); !errors.Is(err, errLockHeld) {
			return err
		}
		if err := l.try(lockShared); err != nil {
			return err
		}
		l.unlock()
		time.Sleep(probePause)
	}
	return errLockHeld
}
