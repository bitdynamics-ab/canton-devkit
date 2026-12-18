//go:build windows

package lifecycle

func lockSharedStack() (release func(), err error) {
	return func() {}, nil
}
