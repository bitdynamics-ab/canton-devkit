//go:build windows

package localnet

func lockSharedStack() (release func(), err error) {
	return func() {}, nil
}
