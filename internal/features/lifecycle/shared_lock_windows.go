//go:build windows

package lifecycle

import "context"

func lockSharedStack(context.Context) (release func(), err error) {
	return func() {}, nil
}
